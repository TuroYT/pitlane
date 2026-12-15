package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/TuroYT/pitlane/internal/pool"
)

// The RAM disks must leave room for the jobs: at most three quarters of the
// memory left after the reserve, refused with the numbers otherwise.
func TestValidateRAMDisk(t *testing.T) {
	prod := pool.MemoryState{Total: 24000 << 20} // pitlane.lan: 23.4 GB
	for _, tc := range []struct {
		name string
		in   Settings
		mem  pool.MemoryState
		want string // "" = accepted, else a part of the refusal
	}{
		{"off", Settings{Slots: 64, RAMDiskGB: 0}, pool.MemoryState{}, ""},
		{"memory unknown", Settings{Slots: 1, RAMDiskGB: 1}, pool.MemoryState{}, "cannot read"},
		// (23.4 - 2) × 3/4 = 16.1 GB for the RAM disks.
		{"11 slots x 1 GB fit", Settings{Slots: 11, RAMDiskGB: 1, MemoryReserveMB: 2048}, prod, ""},
		{"16 slots x 1 GB fit", Settings{Slots: 16, RAMDiskGB: 1, MemoryReserveMB: 2048}, prod, ""},
		{"17 slots x 1 GB do not", Settings{Slots: 17, RAMDiskGB: 1, MemoryReserveMB: 2048}, prod, "17 slots × 1 GB need 17.0 GB, more than the 16.1 GB"},
		{"11 slots x 2 GB do not", Settings{Slots: 11, RAMDiskGB: 2, MemoryReserveMB: 2048}, prod, "lower the RAM disk size or the number of slots"},
		{"5 slots x 3 GB fit", Settings{Slots: 5, RAMDiskGB: 3, MemoryReserveMB: 2048}, prod, ""},
		{"the reserve is capped at half the memory", Settings{Slots: 1, RAMDiskGB: 3, MemoryReserveMB: 1 << 20}, pool.MemoryState{Total: 8 << 30}, ""},
		{"exactly at the limit", Settings{Slots: 3, RAMDiskGB: 4}, pool.MemoryState{Total: 16 << 30}, ""},
		{"one GB over", Settings{Slots: 13, RAMDiskGB: 1}, pool.MemoryState{Total: 16 << 30}, "13.0 GB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := validateRAMDisk(tc.in, tc.mem)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("validateRAMDisk = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPutSettingsRAMDisk(t *testing.T) {
	t.Parallel()
	_, st, fp, h := apiServer(t)
	fp.setMem(pool.MemoryState{Total: 24000 << 20, Reserve: 2 << 30})
	w := send(h, "PUT", "/api/settings", `{"slots":11,"ramDiskGb":2,"memoryReserveMb":2048}`, session("alice"))
	if w.Code != http.StatusBadRequest || !bodyHas(w, "RAM disks of 11 slots") {
		t.Fatalf("%d %s: too large RAM disks must be refused", w.Code, w.Body)
	}
	if got := st.Get("ram_disk_gb", "<unset>"); got != "<unset>" {
		t.Fatalf("a refused request saved ram_disk_gb = %q", got)
	}
	if w := send(h, "PUT", "/api/settings", `{"slots":4,"ramDiskGb":-1}`, session("alice")); w.Code != http.StatusBadRequest || !bodyHas(w, "between 0 (off)") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	code, body := putSettings(t, h, fp, `{"slots":5,"ramDiskGb":3,"memoryReserveMb":2048}`)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	got := decodeSettings(t, body)
	if got.RAMDiskGB != 3 || got.MemTotal != 24000<<20 || got.MemReserve != 2<<30 || st.Get("ram_disk_gb", "") != "3" {
		t.Fatalf("saved %+v, stored %q", got, st.Get("ram_disk_gb", ""))
	}
	if c := LoadPoolConfig(st, t.TempDir()); c.RAMDiskGB != 3 {
		t.Fatalf("pool config %+v", c)
	}
	// An older UI that does not know the field keeps it.
	if code, body := putSettings(t, h, fp, `{"slots":5,"memoryReserveMb":2048}`); code != http.StatusOK || decodeSettings(t, body).RAMDiskGB != 3 {
		t.Fatalf("%d %s: a PUT without ramDiskGb must keep it", code, body)
	}
}
