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
	"regexp"
	"runtime"
	"testing"

	"z.gfire.dev/gvx/internal/testelf"
	"z.gfire.dev/gvx/internal/testimage"
)

// TestProcMapsNamesVDSO reads the guest's /proc/self/maps. As on Linux, the
// VDSO must be named [vdso]: programs that replace their own image without
// execve (uProot) keep the named kernel mappings and unmap the rest, so an
// unnamed VDSO is unmapped while AT_SYSINFO_EHDR still points at it.
func TestProcMapsNamesVDSO(t *testing.T) {
	platform := requireCheckpointCLIPlatform(t)
	catELF, err := testelf.BuildGuestCatELF64(runtime.GOARCH)
	if err != nil {
		t.Fatalf("BuildGuestCatELF64: %v", err)
	}
	layer, err := testimage.Tar(testimage.File{Name: "bin/cat", Data: catELF, Mode: 0o755})
	if err != nil {
		t.Fatalf("testimage.Tar: %v", err)
	}
	regURL := testimage.NewRegistry(t, "vdsomaps", "latest", testimage.Image{
		Arch:       runtime.GOARCH,
		Layers:     [][]byte{layer},
		Entrypoint: []string{"/bin/cat"},
		Cmd:        []string{"/proc/self/maps"},
	})
	var stdout, stderr bytes.Buffer
	code := executeCLI(t.Context(), []string{"run", "-lockdown=false", "-platform=" + platform, "-net=none", "-cache-dir=" + t.TempDir(), "-registry-url=" + regURL, "vdsomaps:latest"}, bytes.NewReader(nil), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run = %d (stderr %q), want 0", code, stderr.String())
	}
	// Exactly one executable mapping named [vdso].
	vdso := regexp.MustCompile(`(?m)^[0-9a-f]+-[0-9a-f]+ r-xp .* \[vdso\]$`)
	if n := len(vdso.FindAllIndex(stdout.Bytes(), -1)); n != 1 {
		t.Fatalf("/proc/self/maps has %d r-xp [vdso] lines, want 1:\n%s", n, stdout.String())
	}
}
