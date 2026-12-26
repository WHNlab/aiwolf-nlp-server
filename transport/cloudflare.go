package transport

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// 直接接続できる構成で転送ヘッダーを信用しないよう、接続元と公開ホストを明示する。
type cloudflareLimits struct {
	host  string
	peers map[netip.Addr]bool
}

func newCloudflareLimits(peers, publicURL string) (*cloudflareLimits, error) {
	if strings.TrimSpace(peers) == "" {
		return nil, nil
	}
	u, err := url.Parse(publicURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("AIWOLF_CLOUDFLARED_IPS には HTTPS の公開 Web URL が必要です")
	}
	limits := &cloudflareLimits{host: u.Host, peers: make(map[netip.Addr]bool)}
	for _, value := range strings.Split(peers, ",") {
		ip, err := netip.ParseAddr(strings.TrimSpace(value))
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			return nil, errors.New("AIWOLF_CLOUDFLARED_IPS には転送元の IP アドレスをカンマ区切りで指定してください")
		}
		limits.peers[ip.Unmap()] = true
	}
	return limits, nil
}

// 利用者IPは回数制限にだけ使う。欠落・重複・不正な値では従来の接続元単位に戻す。
func (s *Server) rateLimitIP(c *gin.Context) string {
	remote := c.RemoteIP()
	limits := s.cloudflareLimits
	if limits == nil || !strings.EqualFold(c.Request.Host, limits.host) {
		return remote
	}
	peer, err := netip.ParseAddr(remote)
	if err != nil || !limits.peers[peer.Unmap()] {
		return remote
	}
	values := c.Request.Header.Values("CF-Connecting-IP")
	if len(values) != 1 {
		return remote
	}
	client, err := netip.ParseAddr(strings.TrimSpace(values[0]))
	if err != nil || client.Zone() != "" || !client.Unmap().IsGlobalUnicast() {
		return remote
	}
	return client.Unmap().String()
}
