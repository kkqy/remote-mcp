package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"remote-mcp/internal/config"
)

// 使用监听地址族直连，不经过环境变量指定的代理。单地址监听时固定出口源地址。
func publicIPTransport(network string, bound *net.TCPAddr) *http.Transport {
	var dialer net.Dialer
	if !bound.IP.IsUnspecified() {
		dialer.LocalAddr = &net.TCPAddr{IP: bound.IP, Zone: bound.Zone}
	}
	return &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _ string, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		},
	}
}

func queryPublicIP(ctx context.Context, transport http.RoundTripper, ipv4 bool) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api64.ipify.org", nil)
	if err != nil {
		return netip.Addr{}, err
	}
	// 单次请求，不跟随重定向。
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return netip.Addr{}, errors.New("Public IP lookup failed")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65))
	if err != nil {
		return netip.Addr{}, err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if len(body) > 64 || err != nil || ip.Zone() != "" || ip.Is4() != ipv4 || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return netip.Addr{}, errors.New("No matching public IP address")
	}
	return ip, nil
}

func writePublicIP(ctx context.Context, out, diagnostics io.Writer, c config.Config, bound *net.TCPAddr, local []netip.Addr, transport http.RoundTripper) error {
	ip, err := queryPublicIP(ctx, transport, bound.IP.To4() != nil)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(diagnostics, "Public IP lookup timed out. The service is still listening.")
		} else {
			fmt.Fprintln(diagnostics, "Unable to determine the public IP. The service is still listening.")
		}
		return nil
	}
	if len(local) == 0 {
		fmt.Fprintln(diagnostics, configHint)
	}
	duplicate := slices.Contains(local, ip)
	hint := "Use the following configuration."
	if duplicate {
		hint = "Use the existing configuration for this address."
	}
	fmt.Fprintf(diagnostics, "Public IP detected by ipify: %s. %s Public reachability has not been verified. If the external port differs, update the port in the URL.\n", redactToken(ip.String(), c.Token), hint)
	if duplicate {
		return nil
	}
	return writeClientConfig(out, ip, bound.Port, c.TLSCert != "", c.Token)
}
