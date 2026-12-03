// Ported from shenaba/2s-ui (GPL-3.0), adapted for s-ui-nexus.
//
// Cluster node management on the master panel: HTTP client per node (cert pin
// or insecure TLS), 5s heartbeat probes into an in-memory status snapshot, and
// node CRUD. Differences from 2s-ui: no notify/tgbot/hub dependencies (status
// lives only in the snapshot, the frontend polls it via api/nodes), and
// deleting a node removes its replica inbounds and their "[node] " links.
package service

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"
	"github.com/felixbennettio/s-ui-next/logger"
	"github.com/felixbennettio/s-ui-next/util/common"

	"gorm.io/gorm"
)

// Live node status lives in an in-memory snapshot rebuilt on every heartbeat
// round (same pattern as onlineResources in stats.go) — a 5s cadence is not
// something we want hitting SQLite. Only online -> not-online transitions
// persist last_seen to the nodes table.

type NodeMem struct {
	Current int64 `json:"current"`
	Total   int64 `json:"total"`
}

type NodeStatus struct {
	State           string  `json:"state"` // online | offline | core-stopped
	Latency         int64   `json:"latency"`
	Cpu             float64 `json:"cpu"`
	Mem             NodeMem `json:"mem"`
	AppVersion      string  `json:"appVersion"`
	CoreVersion     string  `json:"coreVersion"`
	Error           string  `json:"error,omitempty"`
	CheckedAt       int64   `json:"checkedAt"`
	LastOnline      int64   `json:"lastOnline"`
	onlineUsers     []string
	onlineCheckedAt int64
}

var (
	nodeStatusMu sync.RWMutex
	nodeStatuses = map[uint]NodeStatus{}

	nodeClientMu sync.Mutex
	nodeClients  = map[uint]*http.Client{}
)

const (
	nodeProbeTimeout    = 4 * time.Second
	nodeProbeParallel   = 8
	nodeMaxResponseSize = 8 << 20

	// A custom Transport inherits none of http.DefaultTransport's pool
	// hygiene, and a zero IdleConnTimeout means an idle connection is held
	// forever. Nothing reaps the Transport either — its readLoop goroutine
	// keeps it reachable, so a dropped Transport is never collected — and the
	// node panel's own http.Server sets no IdleTimeout, so without this
	// neither end ever hangs up and every short-lived client costs one
	// permanently ESTABLISHED socket (issue #176). Short-lived clients close
	// their pool explicitly; this is the backstop for a path that forgets.
	// Value mirrors http.DefaultTransport's.
	nodeIdleConnTimeout = 90 * time.Second
)

type NodeService struct {
}

// ---------- URL / TLS helpers ----------

func normalizeWebPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		p = "/app/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

func normalizeCertPin(pin string) string {
	pin = strings.ToLower(strings.TrimSpace(pin))
	pin = strings.NewReplacer(":", "", " ", "").Replace(pin)
	return pin
}

// httpStatusError turns a node's non-200 into something diagnosable. 403 is
// almost always the node's own DomainValidator rejecting the Host we dialed:
// the panel answers only to its configured web domain, so an address entered as
// a bare IP is refused before the token is ever read — and the empty body gives
// the operator nothing to go on.
func httpStatusError(status int) error {
	if status == http.StatusForbidden {
		return common.NewError("HTTP 403 from node panel — if it has a web domain configured, its address here must use that domain, not an IP")
	}
	return common.NewErrorf("HTTP %d from node panel", status)
}

func nodeApiURL(n *model.Node, action string) string {
	return strings.TrimRight(n.BaseUrl, "/") + normalizeWebPath(n.WebPath) + "apiv2/" + action
}

func pinVerifier(pin string) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return common.NewError("no peer certificate received")
		}
		sum := sha256.Sum256(rawCerts[0])
		if hex.EncodeToString(sum[:]) != pin {
			return common.NewError("certificate pin mismatch")
		}
		return nil
	}
}

func validateNodeBaseURL(rawURL string) error {
	trimmed := strings.TrimSpace(strings.TrimRight(rawURL, "/"))
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return common.NewError("node baseUrl must be a valid http:// or https:// URL")
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return common.NewError("node baseUrl cannot target link-local or unspecified addresses")
		}
	}
	return nil
}

func sameNodeOrigin(left, right string) bool {
	u1, err1 := url.Parse(strings.TrimSpace(strings.TrimRight(left, "/")))
	u2, err2 := url.Parse(strings.TrimSpace(strings.TrimRight(right, "/")))
	if err1 != nil || err2 != nil {
		return false
	}
	scheme1 := strings.ToLower(u1.Scheme)
	scheme2 := strings.ToLower(u2.Scheme)
	if scheme1 != scheme2 {
		return false
	}
	defaultPort := func(scheme, port string) string {
		if port != "" {
			return port
		}
		if scheme == "https" {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(u1.Hostname(), u2.Hostname()) &&
		defaultPort(scheme1, u1.Port()) == defaultPort(scheme2, u2.Port())
}

func buildNodeHTTPClient(n *model.Node) *http.Client {
	client := &http.Client{
		Timeout: nodeProbeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if strings.HasPrefix(strings.ToLower(n.BaseUrl), "https://") {
		tlsConfig := &tls.Config{}
		if pin := normalizeCertPin(n.CertPin); pin != "" {
			// Pin replaces chain validation entirely: the leaf hash is the trust.
			tlsConfig.InsecureSkipVerify = true
			tlsConfig.VerifyPeerCertificate = pinVerifier(pin)
		} else if n.Insecure {
			tlsConfig.InsecureSkipVerify = true
		}
		client.Transport = &http.Transport{
			TLSClientConfig: tlsConfig,
			IdleConnTimeout: nodeIdleConnTimeout,
		}
	}
	return client
}

// closeIdle hands a node client's idle connections back.
//
// Not client.CloseIdleConnections() directly: buildNodeHTTPClient deliberately
// leaves Transport nil for a plain-http node so it shares
// http.DefaultTransport, and http.Client.CloseIdleConnections falls back to
// that same default transport when Transport is nil. Calling it there would
// empty a pool that belongs to every other caller in the process -- the update
// check, warp, cmd/setting, notify without a proxy -- once a minute, for the
// whole lifetime of one plain-http node. A shared pool needs no help from us:
// it reaps itself on its own IdleConnTimeout.
func closeIdle(client *http.Client) {
	if client == nil || client.Transport == nil || client.Transport == http.DefaultTransport {
		return
	}
	client.CloseIdleConnections()
}

func nodeHTTPClient(n *model.Node) *http.Client {
	nodeClientMu.Lock()
	defer nodeClientMu.Unlock()
	if client, ok := nodeClients[n.Id]; ok {
		return client
	}
	client := buildNodeHTTPClient(n)
	nodeClients[n.Id] = client
	return client
}

func invalidateNodeClient(id uint) {
	nodeClientMu.Lock()
	defer nodeClientMu.Unlock()
	if client, ok := nodeClients[id]; ok {
		// Dropping the map entry alone strands the Transport's idle
		// connections for nodeIdleConnTimeout; the node's address or TLS mode
		// just changed, so they are already useless.
		closeIdle(client)
		delete(nodeClients, id)
	}
}

// nodeGet calls a remote panel's apiv2 GET action and unwraps the
// {success,msg,obj} envelope (api/utils.go) into obj.
func (s *NodeService) nodeGet(n *model.Node, client *http.Client, action string, q url.Values) (json.RawMessage, error) {
	if err := validateNodeBaseURL(n.BaseUrl); err != nil {
		return nil, err
	}
	u := nodeApiURL(n, action)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Token", n.Token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatusError(resp.StatusCode)
	}
	var msg struct {
		Success bool            `json:"success"`
		Msg     string          `json:"msg"`
		Obj     json.RawMessage `json:"obj"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, nodeMaxResponseSize)).Decode(&msg)
	if err != nil {
		return nil, common.NewError("unexpected response: not a panel apiv2 endpoint?")
	}
	if !msg.Success {
		if msg.Msg == "" {
			msg.Msg = "check the API token"
		}
		return nil, common.NewErrorf("node refused: %s", msg.Msg)
	}
	return msg.Obj, nil
}

// ---------- probing ----------

func (s *NodeService) probe(n *model.Node, client *http.Client) NodeStatus {
	start := time.Now()
	status := NodeStatus{CheckedAt: start.Unix()}
	q := url.Values{}
	q.Set("r", "cpu,mem,sys,sbd")
	obj, err := s.nodeGet(n, client, "status", q)
	status.Latency = time.Since(start).Milliseconds()
	if err != nil {
		status.State = "offline"
		status.Error = err.Error()
		return status
	}
	var payload struct {
		Cpu float64 `json:"cpu"`
		Mem struct {
			Current int64 `json:"current"`
			Total   int64 `json:"total"`
		} `json:"mem"`
		Sys struct {
			AppVersion string `json:"appVersion"`
		} `json:"sys"`
		Sbd struct {
			Running bool   `json:"running"`
			Version string `json:"version"`
		} `json:"sbd"`
	}
	if err := json.Unmarshal(obj, &payload); err != nil {
		status.State = "offline"
		status.Error = "unexpected status payload"
		return status
	}
	status.Cpu = payload.Cpu
	status.Mem = NodeMem{Current: payload.Mem.Current, Total: payload.Mem.Total}
	status.AppVersion = payload.Sys.AppVersion
	status.CoreVersion = payload.Sbd.Version
	if payload.Sbd.Running {
		status.State = "online"
		obj, err := s.nodeGet(n, client, "onlines", nil)
		if err != nil {
			logger.Warning("nodes: get onlines from ", n.Name, ": ", err)
			return status
		}
		var online onlines
		if err := json.Unmarshal(obj, &online); err != nil {
			logger.Warning("nodes: decode onlines from ", n.Name, ": ", err)
			return status
		}
		status.onlineUsers = online.User
		status.onlineCheckedAt = time.Now().Unix()
	} else {
		status.State = "core-stopped"
	}
	return status
}

// RefreshAll probes every enabled node with bounded parallelism and atomically
// swaps in a freshly built snapshot. Called by the @every 5s cron job.
func (s *NodeService) RefreshAll() {
	var nodes []*model.Node
	db := database.GetDB()
	err := db.Model(model.Node{}).Where("enable = ?", true).Find(&nodes).Error
	if err != nil {
		logger.Warning("nodes: load for refresh failed: ", err)
		return
	}

	newStatuses := make(map[uint]NodeStatus, len(nodes))
	if len(nodes) > 0 {
		var wg sync.WaitGroup
		var mu sync.Mutex
		sem := make(chan struct{}, nodeProbeParallel)
		for _, n := range nodes {
			wg.Add(1)
			sem <- struct{}{}
			go func(n *model.Node) {
				defer wg.Done()
				defer func() { <-sem }()
				status := s.probe(n, nodeHTTPClient(n))
				mu.Lock()
				newStatuses[n.Id] = status
				mu.Unlock()
			}(n)
		}
		wg.Wait()
	}

	nodeStatusMu.Lock()
	old := nodeStatuses
	for id, status := range newStatuses {
		prev, had := old[id]
		if status.State == "online" {
			status.LastOnline = status.CheckedAt
		} else if had {
			status.LastOnline = prev.LastOnline
		}
		newStatuses[id] = status
	}
	nodeStatuses = newStatuses
	nodeStatusMu.Unlock()

	// Persist last_seen only on online -> not-online transitions. `old` was
	// swapped out under the lock, nothing writes it anymore.
	for id, status := range newStatuses {
		prev, had := old[id]
		if had && prev.State == "online" && status.State != "online" && prev.LastOnline > 0 {
			err = db.Model(model.Node{}).Where("id = ?", id).Update("last_seen", prev.LastOnline).Error
			if err != nil {
				logger.Warning("nodes: persist last_seen failed: ", err)
			}
		}
	}

}

// GetStatuses returns a copy of the live snapshot for API responses.
func (s *NodeService) GetStatuses() map[uint]NodeStatus {
	nodeStatusMu.RLock()
	defer nodeStatusMu.RUnlock()
	out := make(map[uint]NodeStatus, len(nodeStatuses))
	for id, status := range nodeStatuses {
		out[id] = status
	}
	return out
}

// TestNode probes the node described by the (possibly unsaved) form data with
// a one-off client, so Test Connection reflects the form, not the DB row. An
// empty token on an existing node falls back to the stored one.
func (s *NodeService) TestNode(data json.RawMessage) (NodeStatus, error) {
	var node model.Node
	err := json.Unmarshal(data, &node)
	if err != nil {
		return NodeStatus{}, err
	}
	node.BaseUrl = strings.TrimSpace(strings.TrimRight(node.BaseUrl, "/"))
	if err = validateNodeBaseURL(node.BaseUrl); err != nil {
		return NodeStatus{}, err
	}
	if node.Token == "" && node.Id > 0 {
		var oldNode model.Node
		err = database.GetDB().Model(model.Node{}).Select("base_url", "token").Where("id = ?", node.Id).First(&oldNode).Error
		if err != nil {
			return NodeStatus{}, err
		}
		if sameNodeOrigin(oldNode.BaseUrl, node.BaseUrl) {
			node.Token = oldNode.Token
		} else {
			return NodeStatus{}, common.NewError("node API token is required when changing baseUrl")
		}
	}
	client := buildNodeHTTPClient(&node)
	defer closeIdle(client)
	return s.probe(&node, client), nil
}

// ---------- CRUD ----------

// GetAll returns nodes in panel shape. The token never leaves the server —
// only a tokenSet flag does.
func (s *NodeService) GetAll() ([]map[string]interface{}, error) {
	var nodes []*model.Node
	db := database.GetDB()
	err := db.Model(model.Node{}).Find(&nodes).Error
	if err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, map[string]interface{}{
			"id":       n.Id,
			"enable":   n.Enable,
			"name":     n.Name,
			"baseUrl":  n.BaseUrl,
			"webPath":  n.WebPath,
			"insecure": n.Insecure,
			"certPin":  n.CertPin,
			"desc":     n.Desc,
			"lastSeen": n.LastSeen,
			"tokenSet": n.Token != "",
			"dirty":    n.Dirty,
			"lastSync": n.LastSync,
		})
	}
	return out, nil
}

// GetAllWithStatus is GetAll with each node's live heartbeat snapshot merged in
// under "status" (absent until the first probe). s-ui-nexus has no websocket
// hub, so the panel polls this instead of receiving pushes.
func (s *NodeService) GetAllWithStatus() ([]map[string]interface{}, error) {
	nodes, err := s.GetAll()
	if err != nil {
		return nil, err
	}
	statuses := s.GetStatuses()
	for _, n := range nodes {
		id, _ := n["id"].(uint)
		if st, ok := statuses[id]; ok {
			n["status"] = st
		}
	}
	return nodes, nil
}

func (s *NodeService) Save(tx *gorm.DB, act string, data json.RawMessage) error {
	var err error

	switch act {
	case "new", "edit":
		var node model.Node
		err = json.Unmarshal(data, &node)
		if err != nil {
			return err
		}
		node.Name = strings.TrimSpace(node.Name)
		if node.Name == "" {
			return common.NewError("node name is required")
		}
		node.BaseUrl = strings.TrimSpace(strings.TrimRight(node.BaseUrl, "/"))
		if err = validateNodeBaseURL(node.BaseUrl); err != nil {
			return err
		}
		node.WebPath = normalizeWebPath(node.WebPath)
		node.CertPin = normalizeCertPin(node.CertPin)
		if act == "new" {
			node.Id = 0
			node.LastSeen, node.Dirty, node.LastSync, node.Baselines = 0, false, 0, nil
		}
		var oldName string
		if act == "edit" {
			if node.Id == 0 {
				return common.NewError("node id is required")
			}
			// last_seen is heartbeat-owned; don't let a stale form value clobber it.
			// s-ui-nexus: the sync bookkeeping (dirty, last_sync, traffic
			// baselines) is server-owned too. tx.Save writes every column, and
			// a form without baselines would reset them to NULL, so the next
			// traffic collection would fold each client's whole cumulative
			// node counter into the master a second time.
			var oldNode model.Node
			err = tx.Model(model.Node{}).Select("name", "base_url", "token", "last_seen", "dirty", "last_sync", "baselines").Where("id = ?", node.Id).First(&oldNode).Error
			if err != nil {
				return err
			}
			// Empty token on edit means "keep the stored one" only when the target
			// node origin has not changed.
			if node.Token == "" {
				if sameNodeOrigin(oldNode.BaseUrl, node.BaseUrl) {
					node.Token = oldNode.Token
				} else {
					return common.NewError("node API token is required when changing baseUrl")
				}
			}
			oldName = oldNode.Name
			node.LastSeen = oldNode.LastSeen
			node.Dirty = oldNode.Dirty
			node.LastSync = oldNode.LastSync
			node.Baselines = oldNode.Baselines
		}
		if node.Token == "" {
			return common.NewError("node API token is required")
		}
		// The name is the aggregated-link marker (see nodeLinkPrefix), so a
		// bracket in it would make one node's prefix match another's links — the
		// two would then strip and re-add each other's every reconcile. Only
		// enforced on the name actually being introduced: a node created before
		// this rule must stay editable (token, baseUrl, enable) without being
		// forced through a rename it did not ask for.
		if (act == "new" || oldName != node.Name) && strings.ContainsAny(node.Name, "[]") {
			return common.NewError("node name cannot contain [ or ]")
		}
		disabled := !node.Enable
		err = tx.Save(&node).Error
		if err != nil {
			return err
		}
		// GORM leaves a false bool out of the INSERT for a column with a
		// default (enable defaults to true), so a node created switched off
		// was stored switched on.
		if act == "new" && disabled {
			node.Enable = false
			if err = tx.Model(model.Node{}).Where("id = ?", node.Id).Update("enable", false).Error; err != nil {
				return err
			}
		}
		// A rename would orphan the "[old] " aggregated links (refreshNodeLinks
		// keys the prefix on the current name); carry them over in place.
		if oldName != "" && oldName != node.Name {
			if err = renameNodeLinkPrefix(tx, oldName, node.Name); err != nil {
				return err
			}
		}
		invalidateNodeClient(node.Id)
	case "del":
		var id uint
		err = json.Unmarshal(data, &id)
		if err != nil {
			return err
		}
		// s-ui-nexus: deleting a node also removes its replica inbounds
		// (un-adopt) and the "[node] " links they produced, instead of
		// refusing like 2s-ui. Replicas never ran on the local core, so this is
		// DB-only; the node keeps its inbounds and its own @cluster clients.
		if err = removeNodeReplicas(tx, id); err != nil {
			return err
		}
		err = tx.Where("id = ?", id).Delete(model.Node{}).Error
		if err != nil {
			return err
		}
		invalidateNodeClient(id)
		nodeStatusMu.Lock()
		delete(nodeStatuses, id)
		nodeStatusMu.Unlock()
	default:
		return common.NewErrorf("unknown action: %s", act)
	}
	return nil
}

// renameNodeLinkPrefix rewrites the "[old] " prefix on aggregated node links to
// "[new] " across every client, so renaming a node doesn't orphan the external
// links refreshNodeLinks emits under the node name. Runs in the node-save tx.
func renameNodeLinkPrefix(tx *gorm.DB, oldName, newName string) error {
	oldPrefix := nodeLinkPrefix(oldName)
	newPrefix := nodeLinkPrefix(newName)
	var clients []model.Client
	if err := tx.Model(model.Client{}).Find(&clients).Error; err != nil {
		return err
	}
	for i := range clients {
		c := &clients[i]
		var links []map[string]string
		if err := json.Unmarshal(c.Links, &links); err != nil {
			continue
		}
		changed := false
		for _, l := range links {
			if l["type"] != "local" && strings.HasPrefix(l["remark"], oldPrefix) {
				l["remark"] = newPrefix + strings.TrimPrefix(l["remark"], oldPrefix)
				changed = true
			}
		}
		if !changed {
			continue
		}
		newLinks, err := json.MarshalIndent(links, "", "  ")
		if err != nil {
			continue
		}
		if err := tx.Model(model.Client{}).Where("id = ?", c.Id).Update("links", newLinks).Error; err != nil {
			return err
		}
	}
	return nil
}

// removeNodeReplicas drops every replica inbound of a node from the clients
// that reference them (inbounds array + local/"[node] " links) and deletes the
// replica rows. Runs in the node-delete tx.
func removeNodeReplicas(tx *gorm.DB, nodeId uint) error {
	var node model.Node
	if err := tx.Model(model.Node{}).Select("id", "name").Where("id = ?", nodeId).First(&node).Error; err != nil {
		return err
	}
	var replicas []model.Inbound
	if err := tx.Model(model.Inbound{}).Select("id", "tag").Where("node_id = ?", nodeId).Find(&replicas).Error; err != nil {
		return err
	}
	var cs ClientService
	for _, r := range replicas {
		if err := cs.UpdateClientsOnInboundDelete(tx, r.Id, r.Tag); err != nil {
			return err
		}
	}
	if err := stripNodeLinks(tx, node.Name); err != nil {
		return err
	}
	return tx.Where("node_id = ?", nodeId).Delete(model.Inbound{}).Error
}

// stripNodeLinks removes every non-local "[nodeName] " link from all clients.
func stripNodeLinks(tx *gorm.DB, nodeName string) error {
	prefix := nodeLinkPrefix(nodeName)
	var clients []model.Client
	if err := tx.Model(model.Client{}).Select("id", "links").Find(&clients).Error; err != nil {
		return err
	}
	for i := range clients {
		var links []map[string]string
		if err := json.Unmarshal(clients[i].Links, &links); err != nil {
			continue
		}
		kept := make([]map[string]string, 0, len(links))
		for _, l := range links {
			if l["type"] != "local" && strings.HasPrefix(l["remark"], prefix) {
				continue
			}
			kept = append(kept, l)
		}
		if len(kept) == len(links) {
			continue
		}
		newLinks, err := json.MarshalIndent(kept, "", "  ")
		if err != nil {
			return err
		}
		if err := tx.Model(model.Client{}).Where("id = ?", clients[i].Id).Update("links", newLinks).Error; err != nil {
			return err
		}
	}
	return nil
}
