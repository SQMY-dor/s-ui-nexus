package util

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/felixbennettio/s-ui-next/util/common"
)

func GetOutbound(uri string, i int) (*map[string]interface{}, string, error) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return nil, "", common.NewError("Unsupported link format")
	}
	if len(uri) >= 8 && strings.EqualFold(uri[:8], "vmess://") {
		payload := uri[8:]
		if idx := strings.IndexAny(payload, "?#"); idx != -1 {
			payload = payload[:idx]
		}
		return vmess(payload, i)
	}
	u, err := url.Parse(uri)
	if err == nil {
		switch strings.ToLower(u.Scheme) {
		case "vless":
			return vless(u, i)
		case "trojan":
			return trojan(u, i)
		case "hy", "hysteria":
			return hy(u, i)
		case "hy2", "hysteria2":
			return hy2(u, i)
		case "anytls":
			return anytls(u, i)
		case "tuic":
			return tuic(u, i)
		case "ss", "shadowsocks":
			return ss(u, i)
		case "naive+https", "naive+quic", "http2":
			return parseNaiveLink(u, uri, i)
		case "socks", "socks5", "socks5h":
			return socksOrHttp(u, i, "socks")
		case "http", "https":
			return socksOrHttp(u, i, "http")
		}
	}
	return nil, "", common.NewError("Unsupported link format")
}

func splitHostPortWithDefault(u *url.URL, defaultPort int) (string, int, error) {
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		host = u.Hostname()
		portStr = u.Port()
	}
	if host == "" {
		return "", 0, common.NewError("missing server in link")
	}
	port := defaultPort
	if portStr != "" {
		parsed, convErr := strconv.Atoi(portStr)
		if convErr != nil || parsed < 1 || parsed > 65535 {
			return "", 0, common.NewError("invalid server port in link")
		}
		port = parsed
	}
	return host, port, nil
}

func parseVmessPort(raw interface{}) (int, error) {
	switch v := raw.(type) {
	case float64:
		port := int(v)
		if float64(port) == v && port >= 1 && port <= 65535 {
			return port, nil
		}
	case int:
		if v >= 1 && v <= 65535 {
			return v, nil
		}
	case string:
		port, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil && port >= 1 && port <= 65535 {
			return port, nil
		}
	}
	return 0, common.NewError("Invalid vmess port")
}

func isTruthyLinkValue(raw interface{}) bool {
	switch v := raw.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "1" || s == "true" || s == "yes"
	default:
		return false
	}
}

// socksOrHttp reads the socks5:// and http(s):// share links the panel emits
// for socks/http/mixed inbounds (socksLink/httpLink), including cluster node
// links, into sing-box outbounds. Empty credentials are left out, so an
// unauthenticated proxy stays unauthenticated. https means TLS.
func socksOrHttp(u *url.URL, i int, protocol string) (*map[string]interface{}, string, error) {
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		host = u.Hostname()
		portStr = u.Port()
	}
	if host == "" {
		return nil, "", common.NewError("missing server in ", protocol, " link")
	}
	port := 1080
	if protocol == "http" {
		port = 80
		if u.Scheme == "https" {
			port = 443
		}
	}
	if portStr != "" {
		if parsed, convErr := strconv.Atoi(portStr); convErr == nil {
			port = parsed
		}
	}
	tag := u.Fragment
	if tag == "" {
		tag = fmt.Sprintf("%s-%s:%d", protocol, host, port)
	}
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, tag)
	}
	out := map[string]interface{}{
		"type":        protocol,
		"tag":         tag,
		"server":      host,
		"server_port": port,
	}
	if protocol == "socks" {
		out["version"] = "5"
	}
	if u.User != nil {
		if username := u.User.Username(); username != "" {
			out["username"] = username
		}
		if password, ok := u.User.Password(); ok && password != "" {
			out["password"] = password
		}
	}
	if protocol == "http" && u.Scheme == "https" {
		tls := map[string]interface{}{"enabled": true}
		if sni := u.Query().Get("sni"); sni != "" {
			tls["server_name"] = sni
		} else if net.ParseIP(host) == nil {
			tls["server_name"] = host
		}
		if u.Query().Get("allowInsecure") == "1" || u.Query().Get("insecure") == "1" {
			tls["insecure"] = true
		}
		out["tls"] = tls
	}
	return &out, tag, nil
}

// GetOutboundForClash is GetOutbound for the Clash (mihomo) export of external
// links. It additionally keeps a VLESS link's Xray "VLESS Encryption" string
// (mlkem768x25519plus...), which mihomo speaks but sing-box has no field for
// and would reject, so it rides only this path. "none" is the default and says
// nothing. Upstream s-ui #1337, ported via shenaba/2s-ui (GPL-3.0).
func GetOutboundForClash(uri string, i int) (*map[string]interface{}, string, error) {
	outbound, tag, err := GetOutbound(uri, i)
	if err != nil || outbound == nil {
		return outbound, tag, err
	}
	u, perr := url.Parse(uri)
	if perr != nil || u.Scheme != "vless" {
		return outbound, tag, err
	}
	if encryption := strings.TrimSpace(u.Query().Get("encryption")); encryption != "" && encryption != "none" {
		(*outbound)["encryption"] = encryption
	}
	return outbound, tag, err
}

func vmess(data string, i int) (*map[string]interface{}, string, error) {
	dataByte, err := B64StrToByte(data)
	if err != nil {
		return nil, "", err
	}
	var dataJson map[string]interface{}
	err = json.Unmarshal(dataByte, &dataJson)
	if err != nil {
		return nil, "", err
	}
	transport := map[string]interface{}{}
	tp_net, _ := dataJson["net"].(string)
	tp_type, _ := dataJson["type"].(string)
	tp_host, _ := dataJson["host"].(string)
	tp_path, _ := dataJson["path"].(string)
	switch strings.ToLower(tp_net) {
	case "tcp", "":
		if tp_type == "http" {
			transport["type"] = tp_type
			if len(tp_host) > 0 {
				transport["host"] = strings.Split(tp_host, ",")
			}
			transport["path"] = tp_path
		}
	case "http", "h2":
		transport["type"] = "http"
		if len(tp_host) > 0 {
			transport["host"] = strings.Split(tp_host, ",")
		}
		transport["path"] = tp_path
	case "ws":
		transport["type"] = tp_net
		transport["path"] = tp_path
		transport["early_data_header_name"] = "Sec-WebSocket-Protocol"
		if len(tp_host) > 0 {
			transport["headers"] = map[string]interface{}{
				"Host": tp_host,
			}
		}
	case "quic":
		transport["type"] = tp_net
	case "grpc":
		transport["type"] = tp_net
		transport["service_name"] = tp_path
	case "httpupgrade":
		transport["type"] = tp_net
		transport["path"] = tp_path
		transport["host"] = tp_host
	default:
		return nil, "", common.NewError("Invalid vmess")
	}
	tls := map[string]interface{}{}
	vmess_tls, _ := dataJson["tls"].(string)
	if vmess_tls == "tls" {
		tls["enabled"] = true
		tls_sni, _ := dataJson["sni"].(string)
		tls_alpn, _ := dataJson["alpn"].(string)
		tls_insecure := isTruthyLinkValue(dataJson["allowInsecure"])
		tls_fp, _ := dataJson["fp"].(string)
		if len(tls_sni) > 0 {
			tls["server_name"] = tls_sni
		}
		if len(tls_alpn) > 0 {
			tls["alpn"] = strings.Split(tls_alpn, ",")
		}
		if tls_insecure {
			tls["insecure"] = true
		}
		if len(tls_fp) > 0 {
			tls["utls"] = map[string]interface{}{
				"enabled":     true,
				"fingerprint": tls_fp,
			}
		}
		// vmessLink writes it in the JSON body; read it back like the URI forms.
		if tls_ech, _ := dataJson["ech"].(string); tls_ech != "" {
			if ech := echFromLink(tls_ech); ech != nil {
				tls["ech"] = ech
			}
		}
	}
	tag, _ := dataJson["ps"].(string)
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, tag)
	}
	alter_id := 0
	switch aid := dataJson["aid"].(type) {
	case float64:
		alter_id = int(aid)
	case string:
		if parsed, convErr := strconv.Atoi(strings.TrimSpace(aid)); convErr == nil {
			alter_id = parsed
		}
	}
	server, _ := dataJson["add"].(string)
	if strings.TrimSpace(server) == "" {
		return nil, "", common.NewError("Invalid vmess server")
	}
	port, portErr := parseVmessPort(dataJson["port"])
	if portErr != nil {
		return nil, "", portErr
	}
	uuid, _ := dataJson["id"].(string)
	vmess := map[string]interface{}{
		"type":        "vmess",
		"tag":         tag,
		"server":      server,
		"server_port": port,
		"uuid":        uuid,
		"security":    "auto",
		"alter_id":    alter_id,
		"tls":         tls,
		"transport":   transport,
	}
	return &vmess, tag, nil
}

func vless(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.User == nil {
		return nil, "", common.NewError("missing uuid in vless link")
	}
	query, _ := url.ParseQuery(u.RawQuery)
	security := query.Get("security")
	defaultPort := 80
	if security == "tls" || security == "reality" {
		defaultPort = 443
	}
	host, port, err := splitHostPortWithDefault(u, defaultPort)
	if err != nil {
		return nil, "", err
	}
	tp_type := query.Get("type")
	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	vless := map[string]interface{}{
		"type":        "vless",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"uuid":        u.User.Username(),
		"flow":        query.Get("flow"),
		"tls":         getTls(security, &query),
		"transport":   getTransport(tp_type, &query),
	}
	return &vless, tag, nil
}

func trojan(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.User == nil {
		return nil, "", common.NewError("missing password in trojan link")
	}
	query, _ := url.ParseQuery(u.RawQuery)
	security := query.Get("security")
	defaultPort := 80
	if security == "tls" || security == "reality" {
		defaultPort = 443
	}
	host, port, err := splitHostPortWithDefault(u, defaultPort)
	if err != nil {
		return nil, "", err
	}
	tp_type := query.Get("type")
	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	trojan := map[string]interface{}{
		"type":        "trojan",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    u.User.Username(),
		"tls":         getTls(security, &query),
		"transport":   getTransport(tp_type, &query),
	}
	return &trojan, tag, nil
}

func hy(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := splitHostPortWithDefault(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	hy := map[string]interface{}{
		"type":        "hysteria",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"obfs":        query.Get("obfsParam"),
		"auth_str":    query.Get("auth"),
		"tls":         getQuicTls(security, &query),
	}
	down, _ := strconv.Atoi(query.Get("downmbps"))
	up, _ := strconv.Atoi(query.Get("upmbps"))
	recv_window_conn, _ := strconv.Atoi(query.Get("recv_window_conn"))
	recv_window, _ := strconv.Atoi(query.Get("recv_window"))
	if down > 0 {
		hy["down_mbps"] = down
	}
	if up > 0 {
		hy["up_mbps"] = up
	}
	if recv_window_conn > 0 {
		hy["recv_window_conn"] = recv_window_conn
	}
	if recv_window > 0 {
		hy["recv_window"] = recv_window
	}
	return &hy, tag, nil
}

func hy2(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.User == nil {
		return nil, "", common.NewError("missing password in hysteria2 link")
	}
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := splitHostPortWithDefault(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	hy2 := map[string]interface{}{
		"type":        "hysteria2",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    u.User.Username(),
		"tls":         getQuicTls(security, &query),
	}
	down, _ := strconv.Atoi(query.Get("downmbps"))
	up, _ := strconv.Atoi(query.Get("upmbps"))
	obfs := query.Get("obfs")
	mport := strings.ReplaceAll(query.Get("mport"), "-", ":")
	fastopen := query.Get("fastopen")
	if down > 0 {
		hy2["down_mbps"] = down
	}
	if up > 0 {
		hy2["up_mbps"] = up
	}
	if obfs == "salamander" {
		hy2["obfs"] = map[string]interface{}{
			"type":     "salamander",
			"password": query.Get("obfs-password"),
		}
	}
	if len(mport) > 0 {
		hy2["server_ports"] = strings.Split(mport, ",")
	}
	if fastopen == "1" || fastopen == "true" {
		hy2["fastopen"] = true
	}
	return &hy2, tag, nil
}

func anytls(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.User == nil {
		return nil, "", common.NewError("missing password in anytls link")
	}
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := splitHostPortWithDefault(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	anytls := map[string]interface{}{
		"type":        "anytls",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    u.User.Username(),
		"tls":         getTls(security, &query),
	}
	return &anytls, tag, nil
}

func tuic(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.User == nil {
		return nil, "", common.NewError("missing credentials in tuic link")
	}
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := splitHostPortWithDefault(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	password, _ := u.User.Password()
	tuic := map[string]interface{}{
		"type":               "tuic",
		"tag":                tag,
		"server":             host,
		"server_port":        port,
		"uuid":               u.User.Username(),
		"password":           password,
		"congestion_control": query.Get("congestion_control"),
		"udp_relay_mode":     query.Get("udp_relay_mode"),
		"tls":                getQuicTls(security, &query),
	}
	return &tuic, tag, nil
}

func ss(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.User == nil {
		return nil, "", common.NewError("Unsupported shadowsocks")
	}
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := splitHostPortWithDefault(u, 443)
	if err != nil {
		return nil, "", err
	}
	method := u.User.Username()
	password, ok := u.User.Password()
	if !ok {
		decrypted := StrOrBase64Encoded(method)
		decrypted_arr := strings.Split(decrypted, ":")
		if len(decrypted_arr) > 1 {
			method = decrypted_arr[0]
			password = strings.Join(decrypted_arr[1:], ":")
		} else {
			return nil, "", common.NewError("Unsupported shadowsocks")
		}
	}

	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	ss := map[string]interface{}{
		"type":        "shadowsocks",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"method":      method,
		"password":    password,
	}

	v2ray_type := query.Get("type")
	if len(v2ray_type) > 0 {
		pl_arr := []string{}
		host_header := query.Get("host")
		if query.Get("security") == "tls" {
			pl_arr = append(pl_arr, "tls")
		}
		if v2ray_type == "quic" {
			pl_arr = append(pl_arr, "mode=quic")
		}
		if len(host_header) > 0 {
			pl_arr = append(pl_arr, "host="+host_header)
		}
		ss["plugin"] = "v2ray-plugin"
		ss["plugin_opts"] = strings.Join(pl_arr, ";")
	}
	plugin := query.Get("plugin")
	if len(plugin) > 0 {
		pl_arr := strings.Split(plugin, ";")
		if len(pl_arr) > 0 {
			ss["plugin"] = pl_arr[0]
			ss["plugin_opts"] = strings.Join(pl_arr[1:], ";")
		}
	}
	return &ss, tag, nil
}

func parseNaiveLink(u *url.URL, rawURI string, i int) (*map[string]interface{}, string, error) {
	var host, portStr, username, password string
	var port int

	switch strings.ToLower(u.Scheme) {
	case "http2":
		rawPayload := rawURI
		if idx := strings.Index(rawPayload, "://"); idx != -1 {
			rawPayload = rawPayload[idx+3:]
		}
		if idx := strings.IndexAny(rawPayload, "?#"); idx != -1 {
			rawPayload = rawPayload[:idx]
		}
		decoded := StrOrBase64Encoded(rawPayload)
		if idx := strings.LastIndex(decoded, "@"); idx != -1 {
			userInfo := decoded[:idx]
			hostPort := decoded[idx+1:]
			if idx2 := strings.Index(userInfo, ":"); idx2 != -1 {
				username = userInfo[:idx2]
				password = userInfo[idx2+1:]
			} else {
				username = userInfo
			}
			var splitErr error
			host, portStr, splitErr = net.SplitHostPort(hostPort)
			if splitErr != nil {
				host = strings.Trim(hostPort, "[]")
				portStr = ""
			}
			if host == "" {
				return nil, "", common.NewError("Invalid naive link (http2)")
			}
			if portStr != "" {
				parsed, convErr := strconv.Atoi(portStr)
				if convErr != nil || parsed < 1 || parsed > 65535 {
					return nil, "", common.NewError("Invalid naive link port (http2)")
				}
				port = parsed
			} else {
				port = 443
			}
		} else {
			return nil, "", common.NewError("Invalid naive link (http2)")
		}
	case "naive+https", "naive+quic":
		var err error
		host, port, err = splitHostPortWithDefault(u, 443)
		if err != nil {
			return nil, "", err
		}
		if u.User != nil {
			username = u.User.Username()
			password, _ = u.User.Password()
		}
	default:
		return nil, "", common.NewError("Unsupported naive scheme")
	}

	tag := u.Fragment
	if i > 0 {
		tag = fmt.Sprintf("%d.%s", i, u.Fragment)
	}
	if tag == "" {
		tag = fmt.Sprintf("naive-%d", i)
	}

	naive := map[string]interface{}{
		"type":        "naive",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"username":    username,
		"password":    password,
		"tls":         map[string]interface{}{"enabled": true},
	}

	query := u.Query()
	if peer := query.Get("peer"); peer != "" {
		if tls, ok := naive["tls"].(map[string]interface{}); ok {
			tls["server_name"] = peer
		}
	}
	if insecure := query.Get("insecure"); insecure == "1" || insecure == "true" {
		if tls, ok := naive["tls"].(map[string]interface{}); ok {
			tls["insecure"] = true
		}
	}
	if alpn := query.Get("alpn"); alpn != "" {
		if tls, ok := naive["tls"].(map[string]interface{}); ok {
			tls["alpn"] = strings.Split(alpn, ",")
		}
	}
	if u.Scheme == "naive+quic" {
		naive["quic"] = true
	}

	return &naive, tag, nil
}

func getTransport(tp_type string, q *url.Values) map[string]interface{} {
	transport := map[string]interface{}{}
	tp_host := q.Get("host")
	tp_path := q.Get("path")
	switch strings.ToLower(tp_type) {
	case "tcp", "":
		if q.Get("headerType") == "http" {
			transport["type"] = "http"
			if len(tp_host) > 0 {
				transport["host"] = strings.Split(tp_host, ",")
			}
			transport["path"] = tp_path
		}
	case "http", "h2":
		transport["type"] = "http"
		if len(tp_host) > 0 {
			transport["host"] = strings.Split(tp_host, ",")
		}
		transport["path"] = tp_path
	case "ws":
		transport["type"] = "ws"
		transport["path"] = tp_path
		if len(tp_host) > 0 {
			transport["headers"] = map[string]interface{}{
				"Host": tp_host,
			}
		}
	case "quic":
		transport["type"] = "quic"
	case "grpc":
		transport["type"] = "grpc"
		transport["service_name"] = q.Get("serviceName")
	case "httpupgrade":
		transport["type"] = "httpupgrade"
		transport["path"] = tp_path
		transport["host"] = tp_host
	}
	return transport
}

// getQuicTls is getTls for hysteria, hysteria2 and tuic links, which can carry
// an fp that their protocol cannot honour (StripQuicTls).
func getQuicTls(security string, q *url.Values) map[string]interface{} {
	tls := getTls(security, q)
	delete(tls, "utls")
	return tls
}

func getTls(security string, q *url.Values) map[string]interface{} {
	tls := map[string]interface{}{}
	tls_fp := q.Get("fp")
	tls_sni := q.Get("sni")
	tls_allow_insecure := q.Get("allowInsecure")
	tls_insecure := q.Get("insecure")
	tls_alpn := q.Get("alpn")
	tls_ech := q.Get("ech")
	disable_sni := q.Get("disable_sni")
	switch security {
	case "tls":
		tls["enabled"] = true
	case "reality":
		tls["enabled"] = true
		tls["reality"] = map[string]interface{}{
			"enabled":    true,
			"public_key": q.Get("pbk"),
			"short_id":   q.Get("sid"),
		}
	}
	if len(tls_sni) > 0 {
		tls["server_name"] = tls_sni
	}
	if len(tls_alpn) > 0 {
		tls["alpn"] = strings.Split(tls_alpn, ",")
	}
	if tls_insecure == "1" || tls_insecure == "true" || tls_allow_insecure == "1" || tls_allow_insecure == "true" {
		tls["insecure"] = true
	}
	if len(tls_fp) > 0 {
		tls["utls"] = map[string]interface{}{
			"enabled":     true,
			"fingerprint": tls_fp,
		}
	}
	// The base64 ECHConfigList is wrapped back into the PEM block sing-box
	// reads (stored raw it could not be decoded), and Xray's "domain+DNS"
	// form becomes query_server_name.
	if ech := echFromLink(tls_ech); ech != nil {
		tls["ech"] = ech
	}
	if disable_sni == "1" || disable_sni == "true" {
		tls["disable_sni"] = true
	}
	return tls
}
