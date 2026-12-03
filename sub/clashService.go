package sub

import (
	"fmt"
	"strings"

	"github.com/felixbennettio/s-ui-next/service"
	"github.com/felixbennettio/s-ui-next/util"

	"gopkg.in/yaml.v3"
)

type ClashService struct {
	service.SettingService
	JsonService
	LinkService
}

const basicClashConfig = `mixed-port: 7890
allow-lan: false
mode: rule
log-level: info
external-controller: 127.0.0.1:9090
tun:
  enable: true
  stack: system
  auto-route: true
  auto-detect-interface: true
  dns-hijack:
    - any:53
dns:
  enable: true
  ipv6: false
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  default-nameserver:
    - 8.8.8.8
    - 1.1.1.1
  nameserver:
    - https://doh.pub/dns-query
    - https://1.0.0.1/dns-query
  fallback:
    - tcp://9.9.9.9:53
  fake-ip-filter:
    - "*.lan"
    - localhost
    - "*.local"
rules:
  - GEOIP,Private,DIRECT
  - MATCH,Proxy
`

const ProxyGroups = `- name: Proxy
  type: select
  proxies: []
- name: Auto
  type: url-test
  proxies: []
  url: http://www.gstatic.com/generate_204
  interval: 300
  tolerance: 50
`

func (s *ClashService) GetClash(subId string) (*string, []string, error) {
	client, inDatas, err := s.getData(subId)
	if err != nil {
		return nil, nil, err
	}

	outbounds, outTags, err := s.getOutbounds(client.Config, inDatas)
	if err != nil {
		return nil, nil, err
	}

	links := s.LinkService.GetOutboundLinks(&client.Links)
	tagNumEnable := 0
	if len(links) > 1 {
		tagNumEnable = 1
	}
	for index, link := range links {
		// The Clash-only reader keeps what mihomo speaks and sing-box does not
		// (VLESS encryption).
		json, tag, err := util.GetOutboundForClash(link, (index+1)*tagNumEnable)
		if err == nil && len(tag) > 0 {
			*outbounds = append(*outbounds, *json)
			*outTags = append(*outTags, tag)
		}
	}

	basicConfig, err := s.getClashConfig()
	if err != nil || len(basicConfig) == 0 {
		basicConfig = basicClashConfig
	}

	resultStr, err := s.ConvertToClashMeta(outbounds, basicConfig)
	if err != nil {
		return nil, nil, err
	}

	updateInterval, _ := s.SettingService.GetSubUpdates()
	info := s.SettingService.GetSubInfoOptions()
	headers := util.GetHeaders(client, updateInterval, util.SubInfoOptions{Upload: info.Upload, Download: info.Download, Total: info.Total, Expire: info.Expire})

	return &resultStr, headers, nil
}

func (s *ClashService) getClashConfig() (string, error) {
	subClashExt, err := s.SettingService.GetSubClashExt()
	if err != nil {
		return "", err
	}

	return subClashExt, nil
}

func clashIntValue(v interface{}) (int, bool) {
	switch typed := v.(type) {
	case float64:
		return int(typed), true
	case float32:
		return int(typed), true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case uint:
		return int(typed), true
	case uint64:
		return int(typed), true
	default:
		return 0, false
	}
}

func clashStringSlice(v interface{}) []string {
	switch typed := v.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	case []interface{}:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func (s *ClashService) ConvertToClashMeta(outbounds *[]map[string]interface{}, basicConfig string) (string, error) {
	proxies := make([]interface{}, 0)
	proxyTags := make([]string, 0)
	for _, obMap := range *outbounds {

		t, _ := obMap["type"].(string)
		if t == "selector" || t == "urltest" || t == "direct" {
			continue
		}
		tag, ok := obMap["tag"].(string)
		if !ok || strings.TrimSpace(tag) == "" {
			continue
		}

		proxy := make(map[string]interface{})
		proxy["name"] = tag
		proxy["type"] = t

		server, _ := obMap["server"].(string)
		server = strings.TrimSpace(server)
		if strings.HasPrefix(server, "[") && strings.HasSuffix(server, "]") {
			server = server[1 : len(server)-1]
		}
		proxy["server"] = server

		proxy["port"] = obMap["server_port"]

		switch t {
		case "vmess", "vless", "tuic":
			proxy["uuid"] = obMap["uuid"]
			if t == "vmess" {
				if alterId, ok := clashIntValue(obMap["alter_id"]); ok {
					proxy["alterId"] = alterId
				} else {
					proxy["alterId"] = 0
				}
				proxy["cipher"] = "auto"
			}
			if t == "vless" {
				if flow, ok := obMap["flow"].(string); ok && flow != "" {
					proxy["flow"] = flow
				}
				// Only an external link carries this (util.GetOutboundForClash).
				if encryption, ok := obMap["encryption"].(string); ok && encryption != "" {
					proxy["encryption"] = encryption
				}
			}
			if t == "tuic" {
				if pw, ok := obMap["password"].(string); ok && pw != "" {
					proxy["password"] = pw
				}
				if congestion_control, ok := obMap["congestion_control"].(string); ok && congestion_control != "" {
					proxy["congestion-controller"] = congestion_control
				}
			}
		case "trojan":
			proxy["password"] = obMap["password"]
		case "socks", "http":
			if t == "socks" {
				proxy["type"] = "socks5"
			}
			if username, ok := obMap["username"].(string); ok && username != "" {
				proxy["username"] = username
			}
			if password, ok := obMap["password"].(string); ok && password != "" {
				proxy["password"] = password
			}
		case "hysteria", "hysteria2":
			if up, ok := clashIntValue(obMap["up_mbps"]); ok {
				proxy["up"] = up
			}
			if down, ok := clashIntValue(obMap["down_mbps"]); ok {
				proxy["down"] = down
			}
			if t == "hysteria" {
				if authStr, ok := obMap["auth_str"].(string); ok && authStr != "" {
					proxy["auth-str"] = authStr
				}
				if obfs, ok := obMap["obfs"].(string); ok && obfs != "" {
					proxy["obfs"] = obfs
				}
			} else {
				proxy["password"] = obMap["password"]
				if obfs, ok := obMap["obfs"].(map[string]interface{}); ok {
					if obfsType, ok := obfs["type"].(string); ok && obfsType != "" {
						proxy["obfs"] = obfsType
					}
					if obfsPass, ok := obfs["password"].(string); ok && obfsPass != "" {
						proxy["obfs-password"] = obfsPass
					}
				}
			}

			if portLists := clashStringSlice(obMap["server_ports"]); len(portLists) > 0 {
				ports := make([]string, 0, len(portLists))
				for _, portRange := range portLists {
					ports = append(ports, strings.ReplaceAll(portRange, ":", "-"))
				}
				proxy["ports"] = strings.Join(ports, ",")
			}
		case "anytls":
			proxy["password"] = obMap["password"]
			if tls, ok := obMap["tls"].(map[string]interface{}); ok {
				if sni, ok := tls["server_name"].(string); ok && sni != "" {
					proxy["sni"] = sni
				}
				if insecure, ok := tls["insecure"].(bool); ok && insecure {
					proxy["skip-cert-verify"] = true
				}
			}
		case "shadowsocks":
			proxy["type"] = "ss"
			proxy["cipher"] = obMap["method"]
			proxy["password"] = obMap["password"]
			if network, ok := obMap["network"].(string); ok && network != "tcp" {
				proxy["udp"] = true
			}
			if uot, ok := obMap["udp_over_tcp"].(bool); ok && uot {
				proxy["udp-over-tcp"] = true
			}
		default:
			continue
		}

		// TLS params
		tls, isTls := obMap["tls"].(map[string]interface{})
		if isTls {
			tlsEnabled, ok := tls["enabled"].(bool)
			isTls = ok && tlsEnabled
		}
		if isTls {
			proxy["tls"] = true

			// ALPN if exists
			if alpn := clashStringSlice(tls["alpn"]); len(alpn) > 0 {
				proxy["alpn"] = alpn
			}

			// Add reality if exists
			if reality, ok := tls["reality"].(map[string]interface{}); ok {
				realityEnabled, _ := reality["enabled"].(bool)
				if realityEnabled {
					reality_opts := make(map[string]interface{})
					if pbk, ok := reality["public_key"].(string); ok {
						reality_opts["public-key"] = pbk
					}
					if sid, ok := reality["short_id"].(string); ok {
						reality_opts["short-id"] = sid
					}
					proxy["reality-opts"] = reality_opts
				}
			}
			if utls, ok := tls["utls"].(map[string]interface{}); ok {
				if enabled, ok := utls["enabled"].(bool); ok && enabled {
					if fp, ok := utls["fingerprint"].(string); ok {
						proxy["client-fingerprint"] = fp
					}
				}
			}
			if sni, ok := tls["server_name"].(string); ok && sni != "" {
				if t == "vless" || t == "vmess" {
					proxy["servername"] = sni
				} else {
					proxy["sni"] = sni
				}
			}
			if insecure, ok := tls["insecure"].(bool); ok && insecure {
				proxy["skip-cert-verify"] = insecure
			}
			// ech outbounds
			if ech, ok := tls["ech"].(map[string]interface{}); ok && util.AsBool(ech["enabled"]) {
				if util.HasECHConfig(ech["config"]) {
					// The PEM is decoded and its type checked (an ECH KEYS
					// block must never reach a subscriber); a config that does
					// not convert is left out whole, and ECHConfigBase64 has
					// logged why. Slicing the stored lines positionally, as
					// this used to, kept the END marker for a wrapped body or a
					// trailing empty line.
					if config := util.ECHConfigBase64(ech["config"]); config != "" {
						proxy["ech-opts"] = map[string]interface{}{
							"enable": true,
							"config": config,
						}
					}
				} else if name, _ := ech["query_server_name"].(string); strings.TrimSpace(name) != "" {
					// No config, but a name to look it up under: the client
					// asks that domain's DNS (HTTPS record) for it. With
					// neither, ech-opts stays out and the node connects without
					// ECH, which the server still accepts.
					proxy["ech-opts"] = map[string]interface{}{
						"enable":            true,
						"query-server-name": strings.TrimSpace(name),
					}
				}
			}
		}

		// Transport if exist
		if transport, ok := obMap["transport"].(map[string]interface{}); ok {
			tt, _ := transport["type"].(string)
			switch tt {
			case "http":
				httpOpts := make(map[string]interface{})
				if paths := clashStringSlice(transport["path"]); len(paths) > 0 {
					httpOpts["path"] = paths[0]
				} else if path, ok := transport["path"].(string); ok && path != "" {
					httpOpts["path"] = path
				}
				if hosts := clashStringSlice(transport["host"]); len(hosts) > 0 {
					httpOpts["host"] = hosts[0]
				} else if host, ok := transport["host"].(string); ok && host != "" {
					httpOpts["host"] = host
				}
				if isTls {
					proxy["network"] = "h2"
					proxy["h2-opts"] = httpOpts
				} else {
					proxy["network"] = "http"
					plainOpts := make(map[string]interface{})
					if path, ok := httpOpts["path"]; ok {
						plainOpts["path"] = []interface{}{path}
					}
					if host, ok := httpOpts["host"]; ok {
						plainOpts["host"] = host
					}
					proxy["http-opts"] = plainOpts
				}
			case "ws", "httpupgrade":
				proxy["network"] = "ws"
				wsOpts := make(map[string]interface{})
				if path, ok := transport["path"].(string); ok {
					wsOpts["path"] = path
				}
				// Only the Host header is carried into Clash: the transport's
				// own, else the SNI -- the same rule links and the JSON
				// subscription follow. (headers is an object in sing-box; the
				// old []interface{} check never matched, so no Host was sent.)
				host := util.TransportHost(transport)
				if host == "" {
					host = util.DefaultTransportHost(transport, tls)
				}
				if host != "" {
					wsOpts["headers"] = map[string]interface{}{"Host": host}
				}
				if ed, ok := transport["early_data_header_name"].(string); ok {
					wsOpts["early-data-header-name"] = ed
				}
				if tt == "httpupgrade" {
					wsOpts["v2ray-http-upgrade"] = true
				}
				proxy["ws-opts"] = wsOpts
			case "grpc":
				proxy["network"] = "grpc"
				grpcOpts := make(map[string]interface{})
				if service_name, ok := transport["service_name"].(string); ok {
					grpcOpts["grpc-service-name"] = service_name
				}
				proxy["grpc-opts"] = grpcOpts
			}
		}

		// Multiplex
		if mux, ok := obMap["multiplex"].(map[string]interface{}); ok {
			if enabled, ok := mux["enabled"].(bool); ok && enabled {
				smux := make(map[string]interface{})
				smux["enabled"] = true
				if protocol, ok := mux["protocol"].(string); ok {
					smux["protocol"] = protocol
				}
				if maxConn, ok := clashIntValue(mux["max_connections"]); ok {
					smux["max-connections"] = maxConn
				}
				if minStreams, ok := clashIntValue(mux["min_streams"]); ok {
					smux["min-streams"] = minStreams
				}
				if maxStreams, ok := clashIntValue(mux["max_streams"]); ok {
					smux["max-streams"] = maxStreams
				}
				if _, ok := mux["padding"].(bool); ok {
					smux["padding"] = mux["padding"]
				}
				if brutal, ok := mux["brutal"].(map[string]interface{}); ok {
					if enabled, ok := brutal["enabled"].(bool); ok && enabled {
						brutalOpts := make(map[string]interface{})
						brutalOpts["enabled"] = true
						if up, ok := clashIntValue(brutal["up_mbps"]); ok {
							brutalOpts["up"] = up
						}
						if down, ok := clashIntValue(brutal["down_mbps"]); ok {
							brutalOpts["down"] = down
						}
						smux["brutal-opts"] = brutalOpts
					}
				}
				proxy["smux"] = smux
			}
		}

		proxies = append(proxies, proxy)
		proxyTags = append(proxyTags, tag)
	}

	var proxyGroups []map[string]interface{}
	err := yaml.Unmarshal([]byte(ProxyGroups), &proxyGroups)
	if err != nil {
		return "", fmt.Errorf("parse built-in proxy groups: %w", err)
	}
	if len(proxyGroups) < 2 {
		return "", fmt.Errorf("built-in proxy groups are incomplete")
	}

	autoGroupName, ok := proxyGroups[1]["name"].(string)
	if !ok || autoGroupName == "" {
		return "", fmt.Errorf("built-in auto proxy group has no name")
	}

	var generatedGroups []map[string]interface{}
	if len(proxyTags) > 0 {
		proxyGroups[1]["proxies"] = proxyTags
		proxyGroups[0]["proxies"] = append([]string{autoGroupName}, proxyTags...)
		generatedGroups = []map[string]interface{}{proxyGroups[0], proxyGroups[1]}
	} else {
		proxyGroups[0]["proxies"] = []string{"DIRECT"}
		generatedGroups = []map[string]interface{}{proxyGroups[0]}
	}

	// Merge proxies and proxy groups if exist
	var output map[string]interface{}
	err = yaml.Unmarshal([]byte(basicConfig), &output)
	if err != nil {
		return "", fmt.Errorf("parse Clash base configuration: %w", err)
	}
	if output == nil {
		return "", fmt.Errorf("Clash base configuration is empty")
	}

	if p, ok := output["proxies"].([]interface{}); ok {
		output["proxies"] = append(p, proxies...)
	} else {
		output["proxies"] = proxies
	}

	if pg, ok := output["proxy-groups"].([]interface{}); ok {
		existing := make(map[string]bool, len(pg))
		for _, item := range pg {
			if m, ok := item.(map[string]interface{}); ok {
				if name, ok := m["name"].(string); ok {
					existing[name] = true
				}
			}
		}
		for _, grp := range generatedGroups {
			name, _ := grp["name"].(string)
			if !existing[name] {
				pg = append(pg, grp)
			}
		}
		output["proxy-groups"] = pg
	} else {
		output["proxy-groups"] = generatedGroups
	}

	result, err := yaml.Marshal(output)
	if err != nil {
		return "", err
	}
	return string(result), nil
}
