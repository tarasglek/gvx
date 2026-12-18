// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package rungvx

import (
	"context"
	"os"
	"sync"
	"syscall"
)

// signalRelay passes the first SIGINT or SIGTERM of the host process to a
// running guest. It cancels the command context when no guest runs, when the
// delivery fails, and on every later signal.
type signalRelay struct {
	mu      sync.Mutex
	deliver func(sigName string) error
}

type signalRelayKey struct{}

func (r *signalRelay) serve(sigCh <-chan os.Signal, cancel context.CancelFunc) {
	for sig := range sigCh {
		name := "SIGINT"
		if sig == syscall.SIGTERM {
			name = "SIGTERM"
		}
		r.mu.Lock()
		deliver := r.deliver
		r.deliver = nil
		r.mu.Unlock()
		if deliver == nil || deliver(name) != nil {
			cancel()
			return
		}
	}
}

// forwardSignalsTo routes the first host signal of ctx to deliver and returns
// a function that ends the routing. It does nothing when ctx has no relay.
func forwardSignalsTo(ctx context.Context, deliver func(sigName string) error) func() {
	r, ok := ctx.Value(signalRelayKey{}).(*signalRelay)
	if !ok {
		return func() {}
	}
	set := func(f func(string) error) {
		r.mu.Lock()
		r.deliver = f
		r.mu.Unlock()
	}
	set(deliver)
	return func() { set(nil) }
}
