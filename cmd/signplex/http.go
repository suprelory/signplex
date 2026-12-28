package main

import (
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"strings"

	"signplex/internal/api"
)

func httpOptions(stderr io.Writer) (api.Options, error) {
	var opts api.Options
	accessLog, err := parseBoolEnv("SIGNPLEX_ACCESS_LOG", false)
	if err != nil {
		return opts, err
	}
	if accessLog {
		opts.AccessLog = slog.New(slog.NewJSONHandler(stderr, nil))
	}
	secure, err := parseBoolEnv("SIGNPLEX_SECURE_COOKIE", false)
	if err != nil {
		return opts, err
	}
	opts.SecureCookie = secure
	raw := strings.TrimSpace(os.Getenv("SIGNPLEX_TRUSTED_PROXIES"))
	if raw == "" {
		return opts, nil
	}
	for item := range strings.SplitSeq(raw, ",") {
		item = strings.TrimSpace(item)
		if ip, err := netip.ParseAddr(item); err == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			opts.TrustedProxies = append(opts.TrustedProxies, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() {
			return api.Options{}, errors.New("SIGNPLEX_TRUSTED_PROXIES 无效，请填写可信反代的 IP 或非 /0 的 IPv4、IPv6 网段")
		}
		opts.TrustedProxies = append(opts.TrustedProxies, prefix.Masked())
	}
	return opts, nil
}
