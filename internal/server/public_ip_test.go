package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"remote-mcp/internal/config"
)

type publicIPStub func(*http.Request) (*http.Response, error)

func (f publicIPStub) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunPublicIP(t *testing.T) {
	t.Run("查询期间可连接", func(t *testing.T) { testRunPublicIP(t, false) })
	t.Run("查询失败后可连接", func(t *testing.T) { testRunPublicIP(t, true) })
}

func testRunPublicIP(t *testing.T, fail bool) {
	c := config.Default()
	c.Token = testToken
	c.Listen = "0.0.0.0:0"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var diag bytes.Buffer
	messages := make(chan []byte, 8)
	ready := make(chan []byte, 2)
	done := make(chan error, 1)
	enumerate := func() ([]Interface, error) {
		return []Interface{{Up: true, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.1")}}}, nil
	}
	pending := make(chan int, 1)
	release := make(chan struct{})
	transport := func(network string, bound *net.TCPAddr) *http.Transport {
		if network != "tcp4" || !bound.IP.IsUnspecified() || bound.Port == 0 {
			t.Errorf("查询未使用实际监听地址: %s %s", network, bound)
		}
		tr := &http.Transport{}
		tr.RegisterProtocol("https", publicIPStub(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" || r.URL.String() != "https://api64.ipify.org" || len(r.Header) != 0 || r.Body != nil {
				t.Error("公网查询只允许无凭据的 HTTPS GET")
			}
			pending <- bound.Port
			select {
			case <-release:
				if fail {
					return nil, errors.New(testToken)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("203.0.113.20\n"))}, nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}))
		return tr
	}
	go func() {
		done <- run(ctx, c, startupSink{ready}, io.MultiWriter(&diag, startupSink{messages}), enumerate, transport)
	}()
	var port string
	select {
	case n := <-pending:
		port = strconv.Itoa(n)
	case err := <-done:
		t.Fatal("未发起查询", err)
	case <-ctx.Done():
		t.Fatal("等待查询超时")
	}
	checkConfig := func(ip string) {
		t.Helper()
		select {
		case data := <-ready:
			entry := decodeOpenCodeEntry(t, json.NewDecoder(bytes.NewReader(data)))
			headers, ok := entry["headers"].(map[string]any)
			if !ok || headers["Authorization"] != "Bearer "+testToken || entry["url"] != "http://"+ip+":"+port+"/mcp" {
				t.Fatal("配置地址、动态端口或凭据错误")
			}
		case <-ctx.Done():
			t.Fatal("等待启动配置超时")
		}
	}
	checkConfig("10.0.0.1")
	if fail {
		close(release)
		// 等待失败诊断，确保初始化请求发生在查询结束后。
		for {
			select {
			case msg := <-messages:
				if !bytes.Contains(msg, []byte("Unable to determine the public IP")) {
					continue
				}
			case err := <-done:
				t.Fatal("查询失败后服务退出", err)
			case <-ctx.Done():
				t.Fatal("等待查询失败提示超时")
			}
			break
		}
	}
	response, _ := rpc(t, &http.Client{Timeout: 2 * time.Second}, "http://127.0.0.1:"+port+"/mcp", "", initialize)
	if response.StatusCode != 200 {
		t.Fatal("本地 MCP 不可用", response.StatusCode)
	}
	if !fail {
		close(release)
		checkConfig("203.0.113.20")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("关闭超时")
	}
	if len(ready) != 0 || strings.Contains(diag.String(), "203.0.113.20") == fail || strings.Contains(diag.String(), testToken) {
		t.Fatal("公网配置重复、诊断缺失或泄露凭据")
	}
}

func TestPublicIPConfigurations(t *testing.T) {
	c := config.Default()
	c.TLSCert = "cert.pem"
	bound := &net.TCPAddr{IP: net.IPv6zero, Port: 8443}
	ip := netip.MustParseAddr("2001:db8::1")
	for _, tt := range []struct {
		name  string
		body  string
		local []netip.Addr
		hint  string
	}{
		{"无网卡配置", ip.String(), nil, "reachability"},
		{"已有同一地址", ip.String(), []netip.Addr{ip}, "existing configuration"},
		{"地址族不符", "203.0.113.20", nil, "Unable"},
		{"私网", "fd00::1", nil, "Unable"},
		{"回环", "::1", nil, "Unable"},
		{"非法响应", testToken, nil, "Unable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			stub := publicIPStub(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tt.body))}, nil
			})
			if err := writePublicIP(t.Context(), &out, &diag, c, bound, tt.local, stub); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(diag.String(), tt.hint) || strings.Contains(diag.String(), testToken) {
				t.Fatal("公网配置诊断错误")
			}
			dec := json.NewDecoder(&out)
			if tt.hint == "reachability" {
				entry := decodeOpenCodeEntry(t, dec)
				if _, hasHeaders := entry["headers"]; hasHeaders || entry["url"] != "https://[2001:db8::1]:8443/mcp" {
					t.Fatal("匿名 IPv6 公网配置错误")
				}
			}
			if err := dec.Decode(new(map[string]any)); !errors.Is(err, io.EOF) {
				t.Fatal("存在多余输出")
			}
		})
	}
}

func TestPublicIPTimeoutAndCancellation(t *testing.T) {
	for _, stop := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		var out, diag bytes.Buffer
		stub := publicIPStub(func(r *http.Request) (*http.Response, error) {
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) > 2*time.Second {
				t.Fatal("查询未设置两秒时限")
			}
			if stop {
				cancel()
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		err := writePublicIP(ctx, &out, &diag, config.Default(), &net.TCPAddr{IP: net.IPv4zero}, nil, stub)
		cancel()
		if err != nil || out.Len() != 0 || strings.Contains(diag.String(), "timed out") == stop {
			t.Fatal("超时应提示，取消应静默退出", err)
		}
	}
}

func TestPublicIPSkipped(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		c := config.Default()
		c.Listen = listen
		c.Token = testToken
		c.PublicIP = listen == "127.0.0.1:0"
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		transport := func(string, *net.TCPAddr) *http.Transport {
			t.Fatal("回环或显式关闭时不应查询")
			return nil
		}
		if err := run(ctx, c, io.Discard, io.Discard, LocalInterfaces, transport); err != nil {
			t.Fatal(err)
		}
	}
}
