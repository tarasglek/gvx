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

//go:build linux

package fsutil

import (
	"encoding/binary"
	"testing"

	"z.gfire.dev/gvx/internal/xsys/unix"
	"z.gfire.dev/gvx/pkg/hostarch"
	"z.gfire.dev/gvx/pkg/safemem"
	"z.gfire.dev/gvx/pkg/sentry/memmap"
)

var precisePage = uint64(hostarch.PageSize)

// newPreciseTestFile returns an MmapPreciseFile over a memfd in which every
// 8-byte word in [base, base+pages*PageSize) holds its own file offset.
func newPreciseTestFile(t *testing.T, base uint64, pages int) *MmapPreciseFile {
	t.Helper()
	fd, err := unix.MemfdCreate("mmap-precise-test", 0)
	if err != nil {
		t.Fatalf("memfd_create: %v", err)
	}
	size := precisePage * uint64(pages)
	if err := unix.Ftruncate(fd, int64(base+size)); err != nil {
		t.Fatalf("ftruncate: %v", err)
	}
	buf := make([]byte, size)
	for off := uint64(0); off < size; off += 8 {
		binary.LittleEndian.PutUint64(buf[off:], base+off)
	}
	if _, err := unix.Pwrite(fd, buf, int64(base)); err != nil {
		t.Fatalf("pwrite: %v", err)
	}
	f := &MmapPreciseFile{}
	f.SetFD(fd)
	fr := memmap.FileRange{Start: base, End: base + size}
	f.IncRef(fr, 0)
	t.Cleanup(func() {
		f.MappableRelease()
		f.DecRef(fr) // unmaps everything and closes fd
	})
	return f
}

// checkPreciseMapping maps fr and checks that the returned blocks cover
// exactly fr and expose the file contents at fr.
func checkPreciseMapping(t *testing.T, f *MmapPreciseFile, fr memmap.FileRange) {
	t.Helper()
	checkPreciseMappingAt(t, f, fr, hostarch.Read)
}

func checkPreciseMappingAt(t *testing.T, f *MmapPreciseFile, fr memmap.FileRange, at hostarch.AccessType) {
	t.Helper()
	bs, err := f.MapInternal(fr, at)
	if err != nil {
		t.Fatalf("MapInternal(%v): %v", fr, err)
	}
	if got, want := bs.NumBytes(), fr.Length(); got != want {
		t.Fatalf("MapInternal(%v) returned %d bytes, want %d", fr, got, want)
	}
	buf := make([]byte, fr.Length())
	n, err := safemem.CopySeq(safemem.BlockSeqOf(safemem.BlockFromSafeSlice(buf)), bs)
	if err != nil || n != fr.Length() {
		t.Fatalf("copy from MapInternal(%v): n=%d err=%v", fr, n, err)
	}
	for off := uint64(0); off < fr.Length(); off += 8 {
		if got, want := binary.LittleEndian.Uint64(buf[off:]), fr.Start+off; got != want {
			t.Fatalf("MapInternal(%v): word at file offset %#x holds %#x", fr, want, got)
		}
	}
}

// nextTestAddr is where freeAddressRange looks next. Ranges come from a low
// region that neither the kernel (top-down mmap(nil)) nor the Go heap
// (hints at 0xc0<<32) picks, so an unmapped range stays free while a test
// uses it; 1<<37 also fits 39-bit arm64 address spaces.
var nextTestAddr = uint64(1) << 37

// freeAddressRange returns the start of a free, page-aligned address range
// of the given size.
func freeAddressRange(t *testing.T, size uint64) uint64 {
	t.Helper()
	const step = 2 << 20
	for ; nextTestAddr < 1<<38; nextTestAddr += (size + step - 1) / step * step {
		addr, _, errno := unix.Syscall6(unix.SYS_MMAP, uintptr(nextTestAddr), uintptr(size), unix.PROT_NONE,
			unix.MAP_PRIVATE|unix.MAP_ANONYMOUS|unix.MAP_FIXED_NOREPLACE, ^uintptr(0), 0)
		if errno != 0 {
			continue
		}
		if _, _, errno := unix.Syscall(unix.SYS_MUNMAP, addr, uintptr(size), 0); errno != 0 {
			t.Fatalf("munmap: %v", errno)
		}
		if uint64(addr) != nextTestAddr { // kernels before 4.17 treat the flag as a hint
			continue
		}
		nextTestAddr += (size + step - 1) / step * step
		return uint64(addr)
	}
	t.Fatalf("no free %#x-byte range below %#x", size, uint64(1)<<38)
	return 0
}

// TestMmapPreciseFileGapMergesWithNextSegment maps a range whose leading gap
// is filled by a host mapping that merges with the following segment. With
// RequireAddrEqualsFileOffset host addresses equal file offsets, so adjacent
// mappings always merge and the test is deterministic.
func TestMmapPreciseFileGapMergesWithNextSegment(t *testing.T) {
	for _, tc := range []struct {
		name   string
		premap [][2]uint64 // page ranges mapped first
		fr     [2]uint64   // page range mapped last
	}{
		{"last segment", [][2]uint64{{1, 2}}, [2]uint64{0, 2}},
		{"last segment, tail gap", [][2]uint64{{1, 2}}, [2]uint64{0, 4}},
		{"segment follows", [][2]uint64{{1, 2}, {3, 4}}, [2]uint64{0, 2}},
		{"segment follows, covered", [][2]uint64{{1, 2}, {3, 4}}, [2]uint64{0, 4}},
		{"two gaps", [][2]uint64{{1, 2}, {3, 4}, {6, 7}}, [2]uint64{0, 8}},
		{"merges with both neighbors", [][2]uint64{{0, 1}, {2, 3}}, [2]uint64{0, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const pages = 8
			base := freeAddressRange(t, pages*precisePage)
			f := newPreciseTestFile(t, base, pages)
			f.RequireAddrEqualsFileOffset()
			pr := func(p [2]uint64) memmap.FileRange {
				return memmap.FileRange{Start: base + p[0]*precisePage, End: base + p[1]*precisePage}
			}
			for _, p := range tc.premap {
				checkPreciseMapping(t, f, pr(p))
			}
			checkPreciseMapping(t, f, pr(tc.fr))
		})
	}
}

// TestMmapPreciseFileUpgradeMergesWithNeighbors upgrades a read-only segment
// that then merges with writable segments on both sides.
func TestMmapPreciseFileUpgradeMergesWithNeighbors(t *testing.T) {
	const pages = 8
	base := freeAddressRange(t, pages*precisePage)
	f := newPreciseTestFile(t, base, pages)
	f.RequireAddrEqualsFileOffset()
	pr := func(start, end uint64) memmap.FileRange {
		return memmap.FileRange{Start: base + start*precisePage, End: base + end*precisePage}
	}
	checkPreciseMappingAt(t, f, pr(1, 2), hostarch.Read)
	checkPreciseMappingAt(t, f, pr(2, 3), hostarch.ReadWrite)
	checkPreciseMappingAt(t, f, pr(4, 5), hostarch.Read)
	checkPreciseMappingAt(t, f, pr(0, 6), hostarch.ReadWrite)
	checkPreciseMappingAt(t, f, pr(0, 8), hostarch.Read)
}

// TestMmapPreciseFileDescendingFaults maps pages from high to low file
// offsets at kernel-chosen addresses, like page faults of a process that
// touches the end of a host file first. The host kernel allocates mappings
// top-down, so each new mapping usually ends where the previous one starts
// and merges with it.
func TestMmapPreciseFileDescendingFaults(t *testing.T) {
	const pages = 16
	f := newPreciseTestFile(t, 0, pages)
	for p := uint64(pages - 2); ; p -= 2 {
		checkPreciseMapping(t, f, memmap.FileRange{Start: (p + 1) * precisePage, End: (p + 2) * precisePage})
		checkPreciseMapping(t, f, memmap.FileRange{Start: p * precisePage, End: pages * precisePage})
		if p == 0 {
			break
		}
	}
}
