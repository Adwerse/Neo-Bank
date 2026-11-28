package main

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"time"
)

// Every argon2id hash takes argonMemory (19 MiB) for its duration. With no
// bound on concurrent hashing, a burst of a few hundred /login or
// /register requests asked for gigabytes at once — an easy way to run the
// service out of memory. argonSlots caps how many hashes run at a time;
// the rest wait briefly for a slot and give up with 503 rather than queue
// forever.
var (
	argonSlots        = make(chan struct{}, runtime.NumCPU())
	argonQueueTimeout = 5 * time.Second

	errServerBusy = errors.New("password hashing capacity exhausted")
)

// setArgonConcurrency resizes the slot pool. It must be called before the
// server starts handling requests.
func setArgonConcurrency(n int) {
	argonSlots = make(chan struct{}, n)
}

// acquireArgonSlot blocks until a hashing slot is free, the request is
// cancelled, or argonQueueTimeout passes.
func acquireArgonSlot(ctx context.Context) (release func(), err error) {
	timer := time.NewTimer(argonQueueTimeout)
	defer timer.Stop()
	slots := argonSlots
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, errServerBusy
	}
}

// writeHashError maps a failure from hashPassword/verifyPassword (or
// anything wrapping them) to a response: 503 when hashing capacity ran
// out, 500 for everything else.
func writeHashError(w http.ResponseWriter, err error) {
	if errors.Is(err, errServerBusy) {
		writeJSONError(w, http.StatusServiceUnavailable, "server_busy")
		return
	}
	writeJSONError(w, http.StatusInternalServerError, "internal_error")
}
