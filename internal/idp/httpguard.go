// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"errors"
	"io"
	"net/http"
)

// maxResponse is the most a provider answer may carry: discovery, JWKS, token and userinfo documents are small,
// and the libraries that read them do not limit them.
const maxResponse = 1 << 20

var (
	errInsecureEndpoint = errors.New("idp: provider endpoints must be https")
	errResponseTooLarge = errors.New("idp: provider response too large")
)

// guardTransport sits under every call to a provider: discovery documents name the token, userinfo and key
// endpoints, so whoever runs (or has taken over) a provider chooses where the commander connects. Every request
// and every redirect hop must be https (http to a loopback host only when the provider itself is configured on loopback http, for development and tests), and no answer
// is read beyond maxResponse.
type guardTransport struct {
	next         http.RoundTripper
	loopbackHTTP bool // the provider itself is on http loopback (development): its hops may be too
}

func (g guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" && !(g.loopbackHTTP && r.URL.Scheme == "http" && isLoopbackHost(r.URL.Hostname())) {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, errInsecureEndpoint
	}
	next := g.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > maxResponse {
		resp.Body.Close()
		return nil, errResponseTooLarge
	}
	resp.Body = &limitedBody{rc: resp.Body, left: maxResponse}
	return resp, nil
}

// limitedBody fails the read that goes past the limit (a plain LimitReader would cut the document silently).
type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (l *limitedBody) Read(p []byte) (int, error) {
	if l.left < 0 {
		return 0, errResponseTooLarge
	}
	if int64(len(p)) > l.left+1 {
		p = p[:l.left+1]
	}
	n, err := l.rc.Read(p)
	l.left -= int64(n)
	if l.left < 0 {
		return n - int(-l.left), errResponseTooLarge
	}
	return n, err
}

func (l *limitedBody) Close() error { return l.rc.Close() }
