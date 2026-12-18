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
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"z.gfire.dev/gvx/internal/testelf"
)

// TestSignalfdModifyReturnsFD runs a guest that changes a signalfd's mask
// with signalfd4(fd, ...). Linux returns fd; event loops such as dinit's
// store the result as their signalfd, so returning 0 breaks them.
func TestSignalfdModifyReturnsFD(t *testing.T) {
	platform := requireCheckpointCLIPlatform(t)
	guest, err := testelf.BuildGuestSignalfdModifyELF64(runtime.GOARCH)
	if err != nil {
		t.Fatalf("BuildGuestSignalfdModifyELF64: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "sigfd")
	if err := os.WriteFile(bin, guest, 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	// Exit status is (second result - first result) & 0xff; 253 is "returned 0 for fd 3".
	code := executeCLI(t.Context(), []string{"run", "-lockdown=false", "-platform=" + platform, "-net=none", "-cache-dir=" + t.TempDir(), "-bin", bin}, bytes.NewReader(nil), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run = %d (stderr %q), want 0: signalfd4 on an existing signalfd must return that fd", code, stderr.String())
	}
}
