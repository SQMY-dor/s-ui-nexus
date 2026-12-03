package sub

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/felixbennettio/s-ui-next/logger"
	"github.com/felixbennettio/s-ui-next/util"
)

type Link struct {
	Type   string `json:"type"`
	Remark string `json:"remark"`
	Uri    string `json:"uri"`
}

type LinkService struct {
}

func (s *LinkService) GetLinks(linkJson *json.RawMessage, types string, clientInfo string) []string {
	if linkJson == nil {
		return nil
	}
	links := []Link{}
	var result []string
	err := json.Unmarshal(*linkJson, &links)
	if err != nil {
		return nil
	}
	for _, link := range links {
		switch link.Type {
		case "external":
			result = append(result, link.Uri)
		case "sub":
			subLinks := util.GetExternalLink(link.Uri)
			for _, subLink := range strings.Split(subLinks, "\n") {
				if subLink = strings.TrimSpace(subLink); subLink != "" {
					result = append(result, subLink)
				}
			}
		case "local":
			if types == "all" {
				// Links stored before QUIC links stopped carrying fp (#310).
				result = append(result, s.addClientInfo(util.DropQuicLinkFingerprint(link.Uri), clientInfo))
			}
		}
	}
	return result
}

// GetOutboundLinks is GetLinks(.., "external", "") for the JSON and Clash
// formats, which turn each link into an outbound named after its fragment. A
// stored external link without one -- the socks5:// and http:// links of a
// cluster node's mixed/socks/http replica -- gets its remark ("[node] tag")
// as the fragment so it converts into a named outbound instead of being
// dropped, keeping the three formats aligned (issue #30).
func (s *LinkService) GetOutboundLinks(linkJson *json.RawMessage) []string {
	links := []Link{}
	if linkJson == nil || json.Unmarshal(*linkJson, &links) != nil {
		return nil
	}
	var result []string
	for _, link := range links {
		switch link.Type {
		case "external":
			result = append(result, withRemarkFragment(link.Uri, link.Remark))
		case "sub":
			subLinks := util.GetExternalLink(link.Uri)
			for _, subLink := range strings.Split(subLinks, "\n") {
				if subLink = strings.TrimSpace(subLink); subLink != "" {
					result = append(result, subLink)
				}
			}
		}
	}
	return result
}

func withRemarkFragment(uri string, remark string) string {
	remark = strings.TrimSpace(remark)
	if remark == "" || strings.HasPrefix(uri, "vmess://") {
		return uri
	}
	u, err := url.Parse(uri)
	if err != nil || u.Fragment != "" {
		return uri
	}
	u.Fragment = remark
	return u.String()
}

func (s *LinkService) addClientInfo(uri string, clientInfo string) string {
	if len(clientInfo) == 0 {
		return uri
	}
	protocol := strings.SplitN(uri, "://", 2)
	if len(protocol) < 2 {
		return uri
	}
	switch protocol[0] {
	case "vmess":
		var vmessJson map[string]interface{}
		config, err := util.B64StrToByte(protocol[1])
		if err != nil {
			logger.Warning("sub: Error decoding vmess content:", err)
			return uri
		}
		err = json.Unmarshal(config, &vmessJson)
		if err != nil {
			logger.Warning("sub: Error decoding vmess content:", err)
			return uri
		}
		remark, _ := vmessJson["ps"].(string)
		vmessJson["ps"] = remark + clientInfo
		result, err := json.MarshalIndent(vmessJson, "", "  ")
		if err != nil {
			logger.Warning("sub: Error decoding vmess + clientInfo content:", err)
			return uri
		}
		return "vmess://" + util.ByteToB64Str(result)
	default:
		u, err := url.Parse(uri)
		if err != nil {
			if strings.Contains(uri, "#") {
				return uri + url.PathEscape(clientInfo)
			}
			return uri + "#" + url.PathEscape(strings.TrimSpace(clientInfo))
		}
		if u.Fragment != "" {
			u.Fragment += clientInfo
		} else {
			u.Fragment = strings.TrimSpace(clientInfo)
		}
		return u.String()
	}
}
