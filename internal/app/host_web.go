// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"ally-dev/resources"
)

// LAN access is a runtime lease on the desktop API. Neither the interface
// choice nor the ephemeral TLS private key survives closing the listener.
type WebServiceState struct {
	IP, URL, Fingerprint string
	Addresses            []string
	Port                 int
}

// AccessURL uses the actual listener while running. Before startup the
// selected interface and saved API port determine the preview.
func (s WebServiceState) AccessURL(selectedIP string) string {
	if s.URL != "" {
		return s.URL
	}
	if selectedIP == "" || s.Port == 0 {
		return ""
	}
	return webURL(net.JoinHostPort(selectedIP, strconv.Itoa(s.Port)))
}

func webURL(addr string) string { return "https://" + addr + "/" }

type webServer struct {
	state      WebServiceState
	owner      *App
	server     *http.Server
	startedAPI bool
	cancel     context.CancelFunc
}

func webNetworks() []netip.Prefix {
	var out []netip.Prefix
	addresses, _ := net.InterfaceAddrs()
	for _, a := range addresses {
		p, err := netip.ParsePrefix(a.String())
		if err == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) GetWebServiceState() WebServiceState {
	apiSvc.opMu.Lock()
	defer apiSvc.opMu.Unlock()
	if web := apiSvc.web; web != nil {
		return web.state
	}
	var state WebServiceState
	if api, err := a.GetApiServiceState(); err == nil {
		state.Port = api.Port
	}
	for _, p := range webNetworks() {
		state.Addresses = append(state.Addresses, p.Addr().String())
	}
	return state
}

func (a *App) SetWebServiceEnabled(enabled bool, ip string) error {
	apiSvc.opMu.Lock()
	defer apiSvc.opMu.Unlock()
	if !enabled {
		if web := apiSvc.web; web != nil && web.startedAPI {
			return drainApiListenerLocked()
		}
		return stopWebLocked()
	}
	if apiSvc.web != nil {
		return nil
	}
	for _, p := range webNetworks() {
		if p.Addr().String() == ip {
			return a.startWebLocked(p, net.Listen)
		}
	}
	return errors.New("请连接局域网并刷新可用的 IPv4 地址")
}

func (a *App) startWebLocked(network netip.Prefix, listen func(string, string) (net.Listener, error)) error {
	settings, err := loadApiSettings()
	if err != nil {
		return err
	}
	running := runningApiServiceState()
	if running.Enabled {
		settings.Token, settings.Port = running.Token, running.Port
	}
	if settings.Token != "" && len(settings.Token) < 16 {
		return errors.New("请先在 API 设置中重新生成随机 Token，当前 Token 过短")
	}
	ip := network.Addr()
	port := normalizeApiPort(settings.Port)
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(port))
	cert, err := webCertificate(ip)
	if err != nil {
		return err
	}
	listener, err := listen("tcp4", addr)
	if err != nil {
		return err
	}
	startedAPI := !running.Enabled
	if startedAPI {
		if err := a.startApiListenerLocked(settings); err != nil {
			listener.Close()
			return err
		}
	}
	sink, err := newNetworkEventSink(addr, a.apiToken(), networkHistoryDefault)
	if err != nil {
		listener.Close()
		if startedAPI {
			stopApiListenerLocked()
		}
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	sink.done = ctx.Done()
	web := &webServer{
		owner:      a,
		startedAPI: startedAPI,
		cancel:     cancel,
		state:      WebServiceState{IP: ip.String(), Port: port, URL: webURL(addr), Fingerprint: fmt.Sprintf("%X", sha256.Sum256(cert.Certificate[0]))},
		server: &http.Server{
			Handler:           a.webHandler(addr, network, sink),
			BaseContext:       func(net.Listener) context.Context { return ctx },
			TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}},
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       60 * time.Second,
			IdleTimeout:       90 * time.Second,
			MaxHeaderBytes:    32 << 10,
		},
	}
	apiSvc.web = web
	a.webEvents.Store(sink)
	go func() {
		if err := web.server.ServeTLS(listener, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[web] serve: %v", err)
			apiSvc.opMu.Lock()
			defer apiSvc.opMu.Unlock()
			if apiSvc.web == web {
				if web.startedAPI {
					stopApiListenerLocked()
				} else {
					stopWebLocked()
				}
			}
		}
	}()
	return nil
}

func stopWebLocked() error {
	if web := apiSvc.web; web != nil {
		apiSvc.web = nil
		web.owner.webEvents.Store(nil)
		web.cancel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := web.server.Shutdown(ctx); err != nil {
			return errors.Join(err, web.server.Close())
		}
	}
	return nil
}

func webCertificate(ip netip.Addr) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	leaf := &x509.Certificate{
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(0, 3, 0),
		IPAddresses: []net.IP{ip.AsSlice()}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func (a *App) webHandler(addr string, network netip.Prefix, sink *networkEventSink) http.Handler {
	api := http.NewServeMux()
	a.registerAPI(api, true)
	api.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		// Replayed stream deltas can restore active runs. Replayed lifecycle
		// events must not resurrect runs already absent from the session list.
		sink.ring.mu.Lock()
		firstLive := sink.ring.next
		sink.ring.mu.Unlock()
		w.Header().Set("X-Ally-Live-From", strconv.FormatUint(firstLive, 10))
		sink.handleSSE(w, r)
	})
	mux := http.NewServeMux()
	mux.Handle("/api/", apiAuthWithToken(api, func() string { return sink.token }))
	// Only public, immutable shell assets. No directory listing, templated
	// credentials, generated artifacts or access to other embedded files.
	for path, asset := range map[string]string{"/{$}": "web/index.html", "/app.js": "web/app.js", "/style.css": "web/style.css", "/icon.png": "icon.png"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, resources.Assets, asset)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		origin := r.Header.Get("Origin")
		if r.Context().Err() != nil || r.TLS == nil || r.Host != addr || err != nil || !peer.Addr().IsPrivate() || !network.Contains(peer.Addr()) ||
			origin != "" && origin != "https://"+addr {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}
