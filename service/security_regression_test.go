package service

import (
	"crypto/tls"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"
	"github.com/felixbennettio/s-ui-next/network"
)

func TestSettingSaveSkipsVersionEnforcesAllowlistAndUpserts(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "settings.db")); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	s := &SettingService{}

	if isEditableSettingKey("version") || isEditableSettingKey("secret") || isEditableSettingKey("config") || isEditableSettingKey("unknownKey") {
		t.Fatal("non-editable or unknown keys must not be editable")
	}
	if !isEditableSettingKey("webPort") || !isEditableSettingKey("webNginx") {
		t.Fatal("expected webPort and webNginx to be editable")
	}

	// Upsert missing row while silently skipping round-tripped "version".
	if err := s.Save(db, json.RawMessage(`{"webPort":"2097","webPath":"panel","version":"9.9.9"}`)); err != nil {
		t.Fatalf("Save with version and missing rows failed: %v", err)
	}
	if got, err := s.getString("webPort"); err != nil || got != "2097" {
		t.Fatalf("webPort = %q, %v; want 2097", got, err)
	}
	if got, err := s.getString("webPath"); err != nil || got != "/panel/" {
		t.Fatalf("webPath = %q, %v; want /panel/", got, err)
	}
	var versionCount int64
	if err := db.Model(&model.Setting{}).Where("key = ?", "version").Count(&versionCount).Error; err != nil {
		t.Fatal(err)
	}
	if versionCount != 0 {
		t.Fatalf("Save created version row (%d), want 0", versionCount)
	}

	// Existing "version" row is neither rejected nor overwritten.
	if err := s.saveSetting("version", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := s.saveSetting("oidcClientSecret", "real-secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(db, json.RawMessage(`{"version":"2.0.0","oidcClientSecret":"********","webPort":"2098"}`)); err != nil {
		t.Fatalf("Save with existing version and masked OIDC secret failed: %v", err)
	}
	if got, err := s.getString("version"); err != nil || got != "1.0.0" {
		t.Fatalf("version = %q, %v; want 1.0.0", got, err)
	}
	if got, err := s.getString("oidcClientSecret"); err != nil || got != "real-secret" {
		t.Fatalf("oidcClientSecret = %q, %v; want real-secret", got, err)
	}
	if got, err := s.getString("webPort"); err != nil || got != "2098" {
		t.Fatalf("webPort = %q, %v; want 2098", got, err)
	}

	for _, payload := range []string{
		`{"secret":"attacker"}`,
		`{"config":"{}"}`,
		`{"unknownKey":"value"}`,
	} {
		if err := s.Save(db, json.RawMessage(payload)); err == nil {
			t.Errorf("Save(%s) succeeded, want error", payload)
		}
	}
}

func TestOIDCIdentityAndAllowlist(t *testing.T) {
	if _, err := resolveOIDCIdentity(map[string]interface{}{"email": "admin@example.com"}, "email"); err == nil {
		t.Fatal("unverified email claim should be rejected")
	}
	if _, err := resolveOIDCIdentity(map[string]interface{}{"email": "admin@example.com", "email_verified": false}, "email"); err == nil {
		t.Fatal("email_verified=false should be rejected")
	}
	got, err := resolveOIDCIdentity(map[string]interface{}{"email": "admin@example.com", "email_verified": true}, "email")
	if err != nil || got != "admin@example.com" {
		t.Fatalf("verified email = %q, %v", got, err)
	}

	// Non-email claim falls back to verified email, never unverified email, then sub.
	got, err = resolveOIDCIdentity(map[string]interface{}{"preferred_username": "alice", "email": "other@example.com", "email_verified": true}, "")
	if err != nil || got != "alice" {
		t.Fatalf("preferred_username = %q, %v", got, err)
	}
	got, err = resolveOIDCIdentity(map[string]interface{}{"email": "unverified@example.com", "sub": "sub-123"}, "preferred_username")
	if err != nil || got != "sub-123" {
		t.Fatalf("fallback with unverified email = %q, %v; want sub-123", got, err)
	}
	got, err = resolveOIDCIdentity(map[string]interface{}{"email": "verified@example.com", "email_verified": true, "sub": "sub-123"}, "preferred_username")
	if err != nil || got != "verified@example.com" {
		t.Fatalf("fallback with verified email = %q, %v; want verified@example.com", got, err)
	}
	if _, err := resolveOIDCIdentity(map[string]interface{}{}, "preferred_username"); err == nil {
		t.Fatal("empty claims should fail")
	}

	if err := oidcIdentityAllowed("alice", ""); err == nil {
		t.Fatal("empty allowlist should fail closed")
	}
	if err := oidcIdentityAllowed("Alice", "bob, alice@example.com, alice"); err != nil {
		t.Fatalf("allowed identity rejected: %v", err)
	}
	if err := oidcIdentityAllowed("mallory", "alice, bob"); err == nil {
		t.Fatal("unlisted identity should be rejected")
	}
}

func TestTrustedRequestOrigin(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "origin.db")); err != nil {
		t.Fatal(err)
	}
	oldGOOS := hostGOOS
	hostGOOS = "linux"
	t.Cleanup(func() { hostGOOS = oldGOOS })

	s := &AuthService{}

	// 1. webURI overrides untrusted request headers.
	if err := s.saveSetting("webURI", "https://panel.example.com/app/"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "http://10.0.0.5:2095/login", nil)
	req.RemoteAddr = "198.51.100.10:54321"
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Forwarded-Host", "evil.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	if got := s.trustedRequestOrigin(req); got != "https://panel.example.com" {
		t.Fatalf("webURI origin = %q, want https://panel.example.com", got)
	}

	// 2. webDomain without proxy uses configured port.
	_ = s.saveSetting("webURI", "")
	_ = s.saveSetting("webDomain", "panel.example.com")
	_ = s.saveSetting("webPort", "2095")
	_ = s.saveSetting("webNginx", "false")
	if got := s.trustedRequestOrigin(req); got != "http://panel.example.com:2095" {
		t.Fatalf("webDomain origin = %q, want http://panel.example.com:2095", got)
	}
	_ = s.saveSetting("webNginx", "true")
	if got := s.trustedRequestOrigin(req); got != "https://panel.example.com" {
		t.Fatalf("webDomain behind proxy origin = %q, want https://panel.example.com", got)
	}

	// 3. No webURI/webDomain: spoofed Origin and non-loopback proxy headers are ignored.
	_ = s.saveSetting("webDomain", "")
	_ = s.saveSetting("webNginx", "false")
	if got := s.trustedRequestOrigin(req); got != "http://10.0.0.5:2095" {
		t.Fatalf("direct origin = %q, want http://10.0.0.5:2095", got)
	}
	_ = s.saveSetting("webNginx", "true")
	if got := s.trustedRequestOrigin(req); got != "http://10.0.0.5:2095" {
		t.Fatalf("non-loopback proxy headers must be ignored, got %q", got)
	}

	// 4. Loopback proxy headers are honored only when behind proxy.
	loopbackReq := httptest.NewRequest("POST", "http://127.0.0.1:2095/login", nil)
	loopbackReq.RemoteAddr = "127.0.0.1:54321"
	loopbackReq.Header.Set("Origin", "https://evil.example")
	loopbackReq.Header.Set("Forwarded", `for=203.0.113.5;proto=https;host="proxy.example.com:8443"`)
	if got := s.trustedRequestOrigin(loopbackReq); got != "https://proxy.example.com:8443" {
		t.Fatalf("loopback proxy origin = %q, want https://proxy.example.com:8443", got)
	}

	// 5. Direct TLS request derives https scheme.
	_ = s.saveSetting("webNginx", "false")
	tlsReq := httptest.NewRequest("POST", "https://10.0.0.5:2095/login", nil)
	tlsReq.RemoteAddr = "198.51.100.10:54321"
	tlsReq.TLS = &tls.ConnectionState{}
	if got := s.trustedRequestOrigin(tlsReq); got != "https://10.0.0.5:2095" {
		t.Fatalf("TLS origin = %q, want https://10.0.0.5:2095", got)
	}
}

func TestHashAndVerifyAPIToken(t *testing.T) {
	raw := "secret-token-value-12345"
	hashed := HashAPIToken(raw)
	if !strings.HasPrefix(hashed, hashedTokenPrefix) || hashed == raw {
		t.Fatalf("unexpected hashed token format: %q", hashed)
	}
	if hashed != HashAPIToken(raw) {
		t.Fatal("HashAPIToken must be deterministic")
	}
	if !VerifyAPIToken(hashed, raw) {
		t.Fatal("hashed token did not verify matching raw token")
	}
	if VerifyAPIToken(hashed, "wrong-token") {
		t.Fatal("hashed token verified wrong candidate")
	}
	if VerifyAPIToken(hashed, hashed) {
		t.Fatal("passing stored hash as candidate must not verify")
	}
	if VerifyAPIToken("", raw) || VerifyAPIToken(hashed, "") {
		t.Fatal("empty token or hash must not verify")
	}
	// Legacy plaintext storage compatibility.
	if !VerifyAPIToken(raw, raw) {
		t.Fatal("legacy plaintext token did not verify")
	}
	if VerifyAPIToken(raw, "other") {
		t.Fatal("legacy plaintext token verified wrong candidate")
	}
}

func TestNginxValidationHelpers(t *testing.T) {
	for _, p := range []string{"/app/", "sub", "/", "/my-panel/v1/"} {
		if !validNginxPath(p) {
			t.Errorf("validNginxPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{
		"/app/; include /etc/passwd;",
		"/app/{return 200;}",
		"/app/\nlocation /x",
		"/app/ #comment",
		"/app/../secret/",
		`/app/"quoted"/`,
		`/app/'quoted'/`,
		`/app/\escape/`,
	} {
		if validNginxPath(p) {
			t.Errorf("validNginxPath(%q) = true, want false", p)
		}
	}

	for _, listen := range []string{"", "0.0.0.0", "::", "[::]", "127.0.0.1", "::1", "[::1]"} {
		if !validNginxListen(listen) {
			t.Errorf("validNginxListen(%q) = false, want true", listen)
		}
	}
	for _, listen := range []string{
		"localhost",
		"127.0.0.1; include /etc/passwd;",
		"example.com",
		"127.0.0.1\nlisten 80;",
		"[127.0.0.1]",
		"[[::1]]",
		"[::1",
		"127.0.0.1]",
		"[]",
	} {
		if validNginxListen(listen) {
			t.Errorf("validNginxListen(%q) = true, want false", listen)
		}
	}

	if !validNginxFilePath("/root/cert/example.com/fullchain.pem") {
		t.Error("validNginxFilePath rejected valid cert path")
	}
	for _, fp := range []string{
		"",
		"   ",
		"/etc/ssl/a; b.pem",
		"/etc/ssl/a\nb.pem",
		"/etc/ssl/a{b}.pem",
		"/etc/ssl/a#b.pem",
		`/etc/ssl/"a".pem`,
		`/etc/ssl/'a'.pem`,
	} {
		if validNginxFilePath(fp) {
			t.Errorf("validNginxFilePath(%q) = true, want false", fp)
		}
	}
}

func TestMergeWireGuardSecretsMatchesByPublicKeyNotPosition(t *testing.T) {
	oldEndpoint := &model.Endpoint{
		Type:    "wireguard",
		Tag:     "wg0",
		Options: json.RawMessage(`{"private_key":"server-priv","peers":[{"public_key":"pub-a","client_private_key":"priv-a","pre_shared_key":"psk-a"},{"public_key":"pub-b","client_private_key":"priv-b","pre_shared_key":"psk-b"}]}`),
	}
	incoming := json.RawMessage(`{"type":"wireguard","tag":"wg0","private_key":"` + wireGuardRedactedSecret + `","peers":[{"public_key":"pub-b","client_private_key":"` + wireGuardRedactedSecret + `","pre_shared_key":"` + wireGuardRedactedSecret + `"},{"public_key":"pub-new","client_private_key":"","pre_shared_key":""},{"public_key":"pub-a","client_private_key":"` + wireGuardRedactedSecret + `","pre_shared_key":"` + wireGuardRedactedSecret + `","pre_shared_key_clear":true}]}`)
	merged, err := mergeWireGuardSecrets(incoming, oldEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]interface{}
	if err := json.Unmarshal(merged, &root); err != nil {
		t.Fatal(err)
	}
	if root["private_key"] != "server-priv" {
		t.Fatalf("server private_key = %v, want server-priv", root["private_key"])
	}
	peers := listValue(root["peers"])
	if len(peers) != 3 {
		t.Fatalf("len(peers) = %d, want 3", len(peers))
	}
	peerB := mapValue(peers[0])
	if peerB["client_private_key"] != "priv-b" || peerB["pre_shared_key"] != "psk-b" {
		t.Fatalf("reordered peer B got wrong secrets: %#v", peerB)
	}
	peerNew := mapValue(peers[1])
	if stringValue(peerNew["client_private_key"]) != "" || stringValue(peerNew["pre_shared_key"]) != "" {
		t.Fatalf("new peer at old index 1 inherited another peer's secrets: %#v", peerNew)
	}
	peerA := mapValue(peers[2])
	if peerA["client_private_key"] != "priv-a" {
		t.Fatalf("reordered peer A lost client_private_key: %#v", peerA)
	}
	if _, exists := peerA["pre_shared_key"]; exists {
		t.Fatalf("peer A pre_shared_key was not cleared: %#v", peerA)
	}
	if _, exists := peerA["pre_shared_key_clear"]; exists {
		t.Fatalf("peer A pre_shared_key_clear marker was not removed: %#v", peerA)
	}
}

func TestPreserveOmittedClientFields(t *testing.T) {
	stored := &model.Client{
		SubId:      "stored-sub",
		Config:     json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`),
		Links:      json.RawMessage(`[{"remark":"in1","type":"local","uri":"vless://x"}]`),
		Inbounds:   json.RawMessage(`[1,2]`),
		DelayStart: true,
		AutoReset:  true,
		ResetDays:  30,
		NextReset:  1700000000,
		TotalUp:    100,
		TotalDown:  200,
	}

	// Partial payload omitting optional/reset/counter fields preserves stored values.
	partialRaw := map[string]json.RawMessage{
		"id":     json.RawMessage(`1`),
		"name":   json.RawMessage(`"alice"`),
		"enable": json.RawMessage(`true`),
	}
	partial := &model.Client{Id: 1, Name: "alice", Enable: true}
	preserveOmittedClientFields(partial, stored, partialRaw)
	if partial.SubId != "stored-sub" ||
		string(partial.Config) != string(stored.Config) ||
		string(partial.Links) != string(stored.Links) ||
		string(partial.Inbounds) != "[1,2]" ||
		!partial.DelayStart || !partial.AutoReset ||
		partial.ResetDays != 30 || partial.NextReset != 1700000000 ||
		partial.TotalUp != 100 || partial.TotalDown != 200 {
		t.Fatalf("partial edit lost stored fields: %+v", partial)
	}

	// Explicit zero/false values in payload are respected instead of restored.
	explicitRaw := map[string]json.RawMessage{
		"inbounds":   json.RawMessage(`[]`),
		"delayStart": json.RawMessage(`false`),
		"autoReset":  json.RawMessage(`false`),
		"resetDays":  json.RawMessage(`0`),
		"nextReset":  json.RawMessage(`0`),
		"totalUp":    json.RawMessage(`0`),
		"totalDown":  json.RawMessage(`0`),
	}
	explicit := &model.Client{Inbounds: json.RawMessage(`[]`)}
	preserveOmittedClientFields(explicit, stored, explicitRaw)
	if string(explicit.Inbounds) != "[]" || explicit.DelayStart || explicit.AutoReset ||
		explicit.ResetDays != 0 || explicit.NextReset != 0 ||
		explicit.TotalUp != 0 || explicit.TotalDown != 0 {
		t.Fatalf("explicit zero/false values were overwritten: %+v", explicit)
	}
}

func TestCertServiceApplyRejectsWildcardSetDomain(t *testing.T) {
	withFakeHost(t, &hostEnv{}, nil)
	if err := database.InitDB(filepath.Join(t.TempDir(), "cert.db")); err != nil {
		t.Fatal(err)
	}
	var settings SettingService
	if _, err := settings.GetAllSetting(); err != nil {
		t.Fatal(err)
	}
	cp, kp := writeCertPair(t, filepath.Join(t.TempDir(), "wild"), "*.example.com", time.Now().Add(60*24*time.Hour))
	var cs CertService
	if err := cs.SaveManual("*.example.com", cp, kp); err != nil {
		t.Fatal(err)
	}
	network.ReleaseTLS("web")

	if _, err := cs.Apply("*.example.com", []string{"web"}, true, false); err == nil {
		t.Fatal("Apply with setDomain=true accepted a wildcard domain")
	}
	if domain, _ := settings.GetWebDomain(); domain != "" {
		t.Fatalf("webDomain changed to %q after rejected wildcard apply", domain)
	}

	// Applying the wildcard certificate without setDomain remains allowed.
	if _, err := cs.Apply("*.example.com", []string{"web"}, false, false); err != nil {
		t.Fatalf("Apply wildcard without setDomain failed: %v", err)
	}
	if cert, _ := settings.GetCertFile(); cert != cp {
		t.Fatalf("webCertFile = %q, want %q", cert, cp)
	}
}

func TestNewActionZerosIdAndEditRequiresId(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "new-id.db")); err != nil {
		t.Fatal(err)
	}
	prevCore := corePtr
	corePtr = nil
	t.Cleanup(func() { corePtr = prevCore })
	db := database.GetDB()

	// TLS
	tlsSvc := &TlsService{}
	origTls := model.Tls{Name: "tls-orig", Server: json.RawMessage(`{}`), Client: json.RawMessage(`{}`)}
	if err := db.Create(&origTls).Error; err != nil {
		t.Fatal(err)
	}
	if err := tlsSvc.Save(db, "new", json.RawMessage(`{"id":`+strconv.Itoa(int(origTls.Id))+`,"name":"tls-clone","server":{},"client":{}}`), "localhost"); err != nil {
		t.Fatalf("tls new with leftover id failed: %v", err)
	}
	var checkTls model.Tls
	if err := db.First(&checkTls, origTls.Id).Error; err != nil || checkTls.Name != "tls-orig" {
		t.Fatalf("tls new overwrote existing row: %+v, %v", checkTls, err)
	}
	var tlsCount int64
	db.Model(&model.Tls{}).Count(&tlsCount)
	if tlsCount != 2 {
		t.Fatalf("tls count = %d, want 2", tlsCount)
	}
	if err := tlsSvc.Save(db, "edit", json.RawMessage(`{"id":0,"name":"bad"}`), "localhost"); err == nil {
		t.Fatal("tls edit with id=0 should fail")
	}

	// Clients (new + addbulk + edit/editbulk zero-id)
	clientSvc := &ClientService{}
	origClient := model.Client{
		Enable: true, Name: "client-orig", SubId: "orig-sub",
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
	}
	if err := db.Create(&origClient).Error; err != nil {
		t.Fatal(err)
	}
	cid := strconv.Itoa(int(origClient.Id))
	if _, err := clientSvc.Save(db, "new", json.RawMessage(`{"id":`+cid+`,"subId":"orig-sub","enable":true,"name":"client-clone","inbounds":[]}`), "example.com"); err != nil {
		t.Fatalf("client new with leftover id failed: %v", err)
	}
	if _, err := clientSvc.Save(db, "addbulk", json.RawMessage(`[{"id":`+cid+`,"subId":"orig-sub","enable":true,"name":"client-bulk","inbounds":[]},{"id":`+cid+`,"subId":"bulk-shared","enable":true,"name":"client-bulk-2","inbounds":[]},{"id":`+cid+`,"subId":"bulk-shared","enable":true,"name":"client-bulk-3","inbounds":[]}]`), "example.com"); err != nil {
		t.Fatalf("client addbulk with leftover id failed: %v", err)
	}
	var checkClient model.Client
	if err := db.First(&checkClient, origClient.Id).Error; err != nil || checkClient.Name != "client-orig" || checkClient.SubId != "orig-sub" {
		t.Fatalf("client new/addbulk overwrote existing row: %+v, %v", checkClient, err)
	}
	var allClients []model.Client
	if err := db.Find(&allClients).Error; err != nil {
		t.Fatal(err)
	}
	if len(allClients) != 5 {
		t.Fatalf("client count = %d, want 5", len(allClients))
	}
	seenSubIds := map[string]bool{}
	var cloneClient model.Client
	for _, c := range allClients {
		if c.SubId == "" || seenSubIds[c.SubId] {
			t.Fatalf("duplicate or empty client subId: %+v", allClients)
		}
		seenSubIds[c.SubId] = true
		if c.Name == "client-clone" {
			cloneClient = c
		}
	}
	if _, err := clientSvc.Save(db, "edit", json.RawMessage(`{"id":`+strconv.Itoa(int(cloneClient.Id))+`,"subId":"orig-sub","enable":true,"name":"client-clone","inbounds":[]}`), "example.com"); err == nil {
		t.Fatal("client edit with duplicate subId should fail")
	}
	if _, err := clientSvc.Save(db, "edit", json.RawMessage(`{"id":0,"name":"bad"}`), "example.com"); err == nil {
		t.Fatal("client edit with id=0 should fail")
	}
	if _, err := clientSvc.Save(db, "editbulk", json.RawMessage(`[{"id":0,"name":"bad"}]`), "example.com"); err == nil {
		t.Fatal("client editbulk with id=0 should fail")
	}

	// Inbounds
	inbSvc := &InboundService{}
	origInb := model.Inbound{Type: "mixed", Tag: "in-orig", Options: json.RawMessage(`{"listen":"127.0.0.1","listen_port":1080}`)}
	if err := db.Create(&origInb).Error; err != nil {
		t.Fatal(err)
	}
	if err := inbSvc.Save(db, "new", json.RawMessage(`{"id":`+strconv.Itoa(int(origInb.Id))+`,"type":"mixed","tag":"in-clone","listen":"127.0.0.1","listen_port":1081}`), "", "localhost"); err != nil {
		t.Fatalf("inbound new with leftover id failed: %v", err)
	}
	var checkInb model.Inbound
	if err := db.First(&checkInb, origInb.Id).Error; err != nil || checkInb.Tag != "in-orig" {
		t.Fatalf("inbound new overwrote existing row: %+v, %v", checkInb, err)
	}
	var inbCount int64
	db.Model(&model.Inbound{}).Count(&inbCount)
	if inbCount != 2 {
		t.Fatalf("inbound count = %d, want 2", inbCount)
	}
	if err := inbSvc.Save(db, "edit", json.RawMessage(`{"id":0,"type":"mixed","tag":"in-bad"}`), "", "localhost"); err == nil {
		t.Fatal("inbound edit with id=0 should fail")
	}

	// Outbounds
	outSvc := &OutboundService{}
	origOut := model.Outbound{Type: "direct", Tag: "out-orig", Options: json.RawMessage(`{}`)}
	if err := db.Create(&origOut).Error; err != nil {
		t.Fatal(err)
	}
	oid := strconv.Itoa(int(origOut.Id))
	if err := outSvc.Save(db, "new", json.RawMessage(`{"id":`+oid+`,"type":"direct","tag":"out-clone"}`)); err != nil {
		t.Fatalf("outbound new with leftover id failed: %v", err)
	}
	if err := outSvc.Save(db, "new", json.RawMessage(`{"id":`+oid+`,"type":"direct","tag":"out-orig"}`)); err == nil {
		t.Fatal("outbound new with leftover id and duplicate tag must fail")
	}
	var checkOut model.Outbound
	if err := db.First(&checkOut, origOut.Id).Error; err != nil || checkOut.Tag != "out-orig" {
		t.Fatalf("outbound new overwrote existing row: %+v, %v", checkOut, err)
	}
	if err := outSvc.Save(db, "edit", json.RawMessage(`{"id":0,"type":"direct","tag":"out-bad"}`)); err == nil {
		t.Fatal("outbound edit with id=0 should fail")
	}

	// Endpoints
	epSvc := &EndpointService{}
	origEp := model.Endpoint{Type: "tailscale", Tag: "ep-orig", Options: json.RawMessage(`{}`)}
	if err := db.Create(&origEp).Error; err != nil {
		t.Fatal(err)
	}
	eid := strconv.Itoa(int(origEp.Id))
	if err := epSvc.Save(db, "new", json.RawMessage(`{"id":`+eid+`,"type":"tailscale","tag":"ep-clone"}`)); err != nil {
		t.Fatalf("endpoint new with leftover id failed: %v", err)
	}
	if err := epSvc.Save(db, "new", json.RawMessage(`{"id":`+eid+`,"type":"tailscale","tag":"ep-orig"}`)); err == nil {
		t.Fatal("endpoint new with leftover id and duplicate tag must fail")
	}
	var checkEp model.Endpoint
	if err := db.First(&checkEp, origEp.Id).Error; err != nil || checkEp.Tag != "ep-orig" {
		t.Fatalf("endpoint new overwrote existing row: %+v, %v", checkEp, err)
	}
	if err := epSvc.Save(db, "edit", json.RawMessage(`{"id":0,"type":"tailscale","tag":"ep-bad"}`)); err == nil {
		t.Fatal("endpoint edit with id=0 should fail")
	}

	// Services
	srvSvc := &ServicesService{}
	origSrv := model.Service{Type: "derp", Tag: "srv-orig", Options: json.RawMessage(`{}`)}
	if err := db.Create(&origSrv).Error; err != nil {
		t.Fatal(err)
	}
	if err := srvSvc.Save(db, "new", json.RawMessage(`{"id":`+strconv.Itoa(int(origSrv.Id))+`,"type":"derp","tag":"srv-clone"}`)); err != nil {
		t.Fatalf("service new with leftover id failed: %v", err)
	}
	var checkSrv model.Service
	if err := db.First(&checkSrv, origSrv.Id).Error; err != nil || checkSrv.Tag != "srv-orig" {
		t.Fatalf("service new overwrote existing row: %+v, %v", checkSrv, err)
	}
	var srvCount int64
	db.Model(&model.Service{}).Count(&srvCount)
	if srvCount != 2 {
		t.Fatalf("service count = %d, want 2", srvCount)
	}
	if err := srvSvc.Save(db, "edit", json.RawMessage(`{"id":0,"type":"derp","tag":"srv-bad"}`)); err == nil {
		t.Fatal("service edit with id=0 should fail")
	}
}
