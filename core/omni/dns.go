package omni

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

// PrewarmUpstreamDNS 对上游 host 做一次 DNS 解析预热，失败由调用方记录警告。
func PrewarmUpstreamDNS(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return errors.New("omni: 无法从上游 URL 解析主机名")
	}
	host := u.Hostname()
	if _, err := net.DefaultResolver.LookupHost(ctx, host); err != nil {
		return err
	}
	log.Infof("omni 上游 DNS 预热完成 host=%s", host)
	return nil
}
