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
	"bytes"
	"context"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"z.gfire.dev/gvx/internal/testelf"
	"z.gfire.dev/gvx/internal/testimage"
)

// TestRunForwardsFirstSignalToGuest sends SIGTERM to a run whose PID 1 waits
// in a read of stdin. The guest must die of SIGTERM, and run must report that
// status instead of a canceled context.
func TestRunForwardsFirstSignalToGuest(t *testing.T) {
	platform := requireCheckpointCLIPlatform(t)
	catELF, err := testelf.BuildGuestCatELF64(runtime.GOARCH)
	if err != nil {
		t.Fatalf("BuildGuestCatELF64: %v", err)
	}
	layer, err := testimage.Tar(
		testimage.File{Name: "bin/cat", Data: catELF, Mode: 0o755},
		testimage.File{Name: "etc/ready.txt", Data: []byte("sig-ready\n"), Mode: 0o644},
	)
	if err != nil {
		t.Fatalf("testimage.Tar: %v", err)
	}
	regURL := testimage.NewRegistry(t, "sigrelay", "latest", testimage.Image{
		Arch:       runtime.GOARCH,
		Layers:     [][]byte{layer},
		Entrypoint: []string{"/bin/cat"},
		Cmd:        []string{"/etc/ready.txt", "/proc/self/fd/0"},
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sigCh := make(chan os.Signal, 2)
	relay := &signalRelay{}
	go relay.serve(sigCh, cancel)
	t.Cleanup(func() { close(sigCh) })
	ctx = context.WithValue(ctx, signalRelayKey{}, relay)

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	t.Cleanup(func() { _ = stdinW.Close(); _ = stdoutR.Close() })
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- executeCLI(ctx, []string{"run", "-lockdown=false", "-platform=" + platform, "-net=none", "-cache-dir=" + t.TempDir(), "-registry-url=" + regURL, "-i", "sigrelay:latest"}, stdinR, stdoutW, &stderr)
		_ = stdoutW.Close()
	}()
	ready := make([]byte, len("sig-ready\n"))
	if _, err := io.ReadFull(stdoutR, ready); err != nil {
		t.Fatalf("guest did not print the ready line: %v", err)
	}

	sigCh <- syscall.SIGTERM
	select {
	case code := <-done:
		if code != 128+int(syscall.SIGTERM) || strings.Contains(stderr.String(), "context canceled") {
			t.Fatalf("run after SIGTERM = (code %d, stderr %q), want 143 from the guest", code, stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("run did not return after SIGTERM; stderr %q", stderr.String())
	}
}

func TestSignalRelayCancelsWithoutGuestAndOnSecondSignal(t *testing.T) {
	for name, deliver := range map[string]func(string) error{"no guest": nil, "second signal": func(string) error { return nil }} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sigCh := make(chan os.Signal, 2)
			relay := &signalRelay{deliver: deliver}
			go relay.serve(sigCh, cancel)
			if deliver != nil {
				sigCh <- syscall.SIGTERM
			}
			sigCh <- os.Interrupt
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("the relay did not cancel the context")
			}
		})
	}
}
