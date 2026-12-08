package web

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// PreviewRun is resolved by the trusted dispatcher for this authenticated
// request. Transport must route only to the selected run's preview worker.
type PreviewRun struct {
	Context   context.Context
	Release   func()
	Deliver   func(func() error) error
	Private   bool
	Transport http.RoundTripper
}

type PreviewConfig struct {
	Domain, CockpitOrigin string
	Resolve               func(*http.Request, string) (PreviewRun, error)
}

var runLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func NewPreview(config PreviewConfig) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		run, ok := strings.CutSuffix(host, ".preview."+config.Domain)
		if !ok || !runLabel.MatchString(run) || config.Resolve == nil {
			http.NotFound(w, r)
			return
		}
		preview, err := config.Resolve(r, run)
		if preview.Release != nil {
			defer preview.Release()
		}
		if err != nil || preview.Private {
			w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' 'unsafe-inline'; connect-src 'self' wss://%s.preview.%s; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; form-action 'none'; frame-ancestors %s; base-uri 'none'", run, config.Domain, config.CockpitOrigin))
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		clean := path.Clean(r.URL.Path)
		if clean == "/api/v1" || strings.HasPrefix(clean, "/api/v1/") || err != nil || preview.Transport == nil || preview.Context == nil || preview.Deliver == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Construct a fresh resource request. No browser credentials, forwarding
		// headers or body cross the worker boundary.
		if clean != "/" && strings.HasSuffix(r.URL.Path, "/") {
			clean += "/"
		}
		target := url.URL{Scheme: "http", Host: "preview", Path: clean, RawQuery: r.URL.RawQuery}
		req, err := http.NewRequestWithContext(preview.Context, r.Method, target.String(), nil)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		req.Header.Set("Accept", r.Header.Get("Accept"))
		resp, err := preview.Transport.RoundTrip(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || (resp.StatusCode >= 300 && resp.StatusCode < 400) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		// Isolated browser egress is not provisioned by this skeleton. Serve
		// sensitive worker bytes as inert text, including upstream error pages.
		if preview.Private {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		}
		// Never hold the authority fence while waiting for the worker.
		buf := make([]byte, 32<<10)
		started := false
		for {
			n, readErr := 0, io.EOF
			if r.Method != http.MethodHead {
				n, readErr = resp.Body.Read(buf)
			}
			if readErr != nil && readErr != io.EOF {
				if started {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			err = preview.Deliver(func() error {
				rc := http.NewResponseController(w)
				deadline := time.Now().Add(100 * time.Millisecond)
				if expiry, ok := preview.Context.Deadline(); ok && expiry.Before(deadline) {
					deadline = expiry
				}
				if err := rc.SetWriteDeadline(deadline); err != nil {
					return err
				}
				if !started {
					w.WriteHeader(resp.StatusCode)
					started = true
				}
				if n > 0 {
					if _, err := w.Write(buf[:n]); err != nil {
						return err
					}
				}
				return rc.Flush()
			})
			if err != nil {
				if started {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if readErr == io.EOF {
				return
			}
		}
	})
}
