package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientIP(t *testing.T) {
	cases := []struct {
		name       string
		xff        []string
		remoteAddr string
		hops       int
		want       string
	}{
		{"no proxy header", nil, "203.0.113.7:51234", 0, "203.0.113.7"},
		{"gateway-appended entry", []string{"198.51.100.4"}, "172.18.0.5:40000", 0, "198.51.100.4"},
		// The client sent its own X-Forwarded-For; the gateway appended
		// the real address after it. Only the last entry is trusted.
		{"client-spoofed prefix", []string{"1.2.3.4, 198.51.100.4"}, "172.18.0.5:40000", 0, "198.51.100.4"},
		{"multiple header lines", []string{"1.2.3.4", "198.51.100.4"}, "172.18.0.5:40000", 0, "198.51.100.4"},
		// OpenShift: browser -> router -> nginx -> gateway. The router
		// appended the browser (198.51.100.4), nginx the router (10.0.0.1),
		// the gateway nginx (10.128.0.9). A forged "1.2.3.4" from the
		// client sits left of the browser entry and is never chosen.
		{"two trusted hops", []string{"1.2.3.4, 198.51.100.4, 10.0.0.1", "10.128.0.9"}, "10.128.0.5:40000", 2, "198.51.100.4"},
		{"two trusted hops, nothing forged", []string{"198.51.100.4, 10.0.0.1, 10.128.0.9"}, "10.128.0.5:40000", 2, "198.51.100.4"},
		{"fewer entries than hops", []string{"10.0.0.1, 10.128.0.9"}, "10.128.0.5:40000", 2, "10.0.0.1"},
		{"blank entries ignored", []string{" , 198.51.100.4 ,"}, "172.18.0.5:40000", 0, "198.51.100.4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/login", nil)
			r.RemoteAddr = tc.remoteAddr
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := clientIP(r, tc.hops); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAcquireArgonSlot(t *testing.T) {
	oldSlots, oldTimeout := argonSlots, argonQueueTimeout
	t.Cleanup(func() { argonSlots, argonQueueTimeout = oldSlots, oldTimeout })
	setArgonConcurrency(1)
	argonQueueTimeout = 20 * time.Millisecond

	release, err := acquireArgonSlot(context.Background())
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if _, err := acquireArgonSlot(context.Background()); !errors.Is(err, errServerBusy) {
		t.Fatalf("second acquire with the only slot taken: err = %v, want errServerBusy", err)
	}
	release()
	release2, err := acquireArgonSlot(context.Background())
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	release2()
}
