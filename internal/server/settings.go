package server

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/TuroYT/pitlane/internal/cache"
	"github.com/TuroYT/pitlane/internal/pool"
	"github.com/TuroYT/pitlane/internal/store"
)

// Settings editable from the UI.
type Settings struct {
	Slots         int    `json:"slots"`
	RunnerImage   string `json:"runnerImage"`
	DindImage     string `json:"dindImage"`
	CPUShares     int64  `json:"cpuShares"`
	MemoryMB      int64  `json:"memoryMb"`
	CacheScope    string `json:"cacheScope"`
	Mirror        bool   `json:"mirror"`
	QEMU          bool   `json:"qemu"`
	KeepBuildGB   int    `json:"keepBuildGb"`
	MinFreeDiskGB int    `json:"minFreeDiskGb"`
	HistoryDays   int    `json:"historyDays"`
	BaseURL       string `json:"baseUrl"`
	// Bearer token required by /metrics. Never returned: GET only says
	// whether one is set; PUT changes it only when the field is present
	// ("" removes it).
	MetricsToken    *string `json:"metricsToken,omitempty"`
	MetricsTokenSet bool    `json:"metricsTokenSet"`
	// Actions cache served from the host (internal/cache). Its stats are
	// read-only, nil when the cache listener is not running.
	ActionsCache   bool `json:"actionsCache"`
	ActionsCacheGB int  `json:"actionsCacheGb"`
	// Share of the actions cache size one owner may use, in percent.
	ActionsCacheOwnerPct int          `json:"actionsCacheOwnerPct"`
	ActionsCacheStats    *cache.Stats `json:"actionsCacheStats,omitempty"`
	// Memory admission (pool.Admit) and its reserve; slots reserved for
	// strict jobs (pool.AutoStrictSlots = -1: one while a strict target
	// is enabled). StrictSlotsActive is what applies now (read-only).
	MemoryAdmission   bool  `json:"memoryAdmission"`
	MemoryReserveMB   int64 `json:"memoryReserveMb"`
	StrictSlots       int   `json:"strictSlots"`
	StrictSlotsActive int   `json:"strictSlotsActive"`
	// RAM disk per slot (GB, 0 = off, see pool's ramdisk.go). MemTotal and
	// MemReserve (read-only, bytes) let the UI show what it costs.
	RAMDiskGB  int   `json:"ramDiskGb"`
	MemTotal   int64 `json:"memTotal"`
	MemReserve int64 `json:"memReserve"`
}

// Defaults of the settings that are not the pool's own.
const (
	defaultDiskGB = 20 // keep_build_gb, min_free_disk_gb and actions_cache_gb
	// defaultHistoryDays is the job history kept; internal/scaler prunes the
	// history with the same default.
	defaultHistoryDays = 30
)

// LoadPoolConfig reads the pool configuration from the store.
func LoadPoolConfig(st *store.Store, dataDir string) pool.Config {
	return pool.Config{
		StateFile:            filepath.Join(dataDir, "slots.json"),
		Slots:                st.GetInt("slots", DefaultSlots()),
		RunnerImage:          st.Get("runner_image", ""),
		DindImage:            st.Get("dind_image", ""),
		CPUShares:            int64(st.GetInt("cpu_shares", 0)),
		MemoryMB:             int64(st.GetInt("memory_mb", 0)),
		CacheScope:           st.Get("cache_scope", "owner"),
		Mirror:               st.Get("mirror", "true") == "true",
		NoQEMU:               st.Get("qemu", "true") != "true",
		KeepBuildGB:          st.GetInt("keep_build_gb", defaultDiskGB),
		MinFreeDiskGB:        st.GetInt("min_free_disk_gb", defaultDiskGB),
		ActionsCache:         st.Get("actions_cache", "true") == "true",
		ActionsCacheGB:       st.GetInt("actions_cache_gb", defaultDiskGB),
		ActionsCacheOwnerPct: st.GetInt("actions_cache_owner_pct", cache.DefaultOwnerPercent),
		MemoryAdmission:      st.Get("memory_admission", "true") == "true",
		MemoryReserveMB:      int64(st.GetInt("memory_reserve_mb", pool.DefaultMemoryReserveMB)),
		StrictSlots:          st.GetInt("strict_slots", pool.AutoStrictSlots),
		RAMDiskGB:            st.GetInt("ram_disk_gb", 0),
	}
}

// DefaultSlots is half the CPUs, between 1 and 8.
func DefaultSlots() int { return min(8, max(1, runtime.NumCPU()/2)) }

// settings returns the current settings, as GET /api/settings shows them.
func (s *Server) settings(r *http.Request) Settings {
	return s.settingsOf(r, s.pool.Config())
}

// settingsOf shows the pool configuration c with the other settings.
func (s *Server) settingsOf(r *http.Request, c pool.Config) Settings {
	mem := s.pool.Memory()
	return Settings{
		Slots: c.Slots, RunnerImage: c.RunnerImage, DindImage: c.DindImage, CPUShares: c.CPUShares, MemoryMB: c.MemoryMB,
		CacheScope: c.CacheScope, Mirror: c.Mirror, QEMU: !c.NoQEMU, KeepBuildGB: c.KeepBuildGB, MinFreeDiskGB: c.MinFreeDiskGB,
		HistoryDays: s.store.GetInt("history_days", defaultHistoryDays), BaseURL: s.knownBaseURL(r),
		MetricsTokenSet: s.store.Get(metricsTokenKey, "") != "",
		ActionsCache:    c.ActionsCache, ActionsCacheGB: c.ActionsCacheGB, ActionsCacheOwnerPct: c.ActionsCacheOwnerPct,
		ActionsCacheStats: s.actionsCacheStats(),
		MemoryAdmission:   c.MemoryAdmission, MemoryReserveMB: c.MemoryReserveMB, StrictSlots: c.StrictSlots, StrictSlotsActive: s.pool.StrictSlots(),
		RAMDiskGB: c.RAMDiskGB, MemTotal: mem.Total, MemReserve: mem.Reserve,
	}
}

// handleGetSettings answers the current settings.
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.settings(r))
}

// settingKeys are the settings PUT /api/settings saves, in the order the
// audit log lists their changes.
var settingKeys = []string{"slots", "runner_image", "dind_image", "cpu_shares", "memory_mb", "cache_scope", "mirror", "qemu",
	"keep_build_gb", "min_free_disk_gb", "actions_cache", "actions_cache_gb", "actions_cache_owner_pct", "memory_admission", "memory_reserve_mb",
	"strict_slots", "ram_disk_gb", "history_days", "base_url"}

// settingValues are the stored values of the settings in.
func settingValues(in Settings) map[string]string {
	if in.CacheScope != "owner" && in.CacheScope != "shared" {
		in.CacheScope = "owner"
	}
	kv := map[string]string{
		"slots": strconv.Itoa(in.Slots), "runner_image": strings.TrimSpace(in.RunnerImage), "dind_image": strings.TrimSpace(in.DindImage),
		"cpu_shares": strconv.FormatInt(max(0, in.CPUShares), 10), "memory_mb": strconv.FormatInt(max(0, in.MemoryMB), 10),
		"cache_scope": in.CacheScope, "mirror": strconv.FormatBool(in.Mirror), "qemu": strconv.FormatBool(in.QEMU), "keep_build_gb": strconv.Itoa(max(1, in.KeepBuildGB)),
		"history_days":     strconv.Itoa(max(1, in.HistoryDays)),
		"min_free_disk_gb": strconv.Itoa(max(0, in.MinFreeDiskGB)),
		"actions_cache":    strconv.FormatBool(in.ActionsCache), "actions_cache_gb": strconv.Itoa(max(1, in.ActionsCacheGB)),
		"actions_cache_owner_pct": strconv.Itoa(min(100, max(1, in.ActionsCacheOwnerPct))),
		"memory_admission":        strconv.FormatBool(in.MemoryAdmission), "memory_reserve_mb": strconv.FormatInt(max(0, in.MemoryReserveMB), 10),
		"strict_slots": strconv.Itoa(max(pool.AutoStrictSlots, in.StrictSlots)),
		"ram_disk_gb":  strconv.Itoa(max(0, in.RAMDiskGB)),
	}
	if b := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"); b != "" {
		kv["base_url"] = b
	}
	return kv
}

// actionsCacheStats returns the actions cache statistics, nil when the cache
// is not serving.
func (s *Server) actionsCacheStats() *cache.Stats {
	if s.cache == nil {
		return nil
	}
	st := s.cache.Stats()
	return &st
}

const (
	// maxSlots is the most parallel jobs the settings accept.
	maxSlots = 64
	// minMetricsToken is the shortest metrics token accepted.
	minMetricsToken = 16
	// maxRAMDiskGB is the largest RAM disk per slot accepted.
	maxRAMDiskGB = 1024
)

// validateRAMDisk returns why the RAM disks of in cannot fit the host's
// memory mem, or "". Their pages cannot be reclaimed: every slot's RAM disk
// together may use at most three quarters of the memory left after the
// reserve, the rest stays for the jobs themselves.
func validateRAMDisk(in Settings, mem pool.MemoryState) string {
	if in.RAMDiskGB <= 0 {
		return ""
	}
	if mem.Total <= 0 {
		return "the RAM disk needs the host's memory size, which Pitlane cannot read"
	}
	need := int64(in.RAMDiskGB) << 30 * int64(in.Slots)
	reserve := min(max(0, in.MemoryReserveMB)<<20, mem.Total/2)
	limit := (mem.Total - reserve) / 4 * 3
	if need > limit {
		return fmt.Sprintf("RAM disks of %d slots × %d GB need %s, more than the %s they may use "+
			"(three quarters of the host's %s minus the %s reserve): lower the RAM disk size or the number of slots",
			in.Slots, in.RAMDiskGB, gib(need), gib(limit), gib(mem.Total), gib(reserve))
	}
	return ""
}

// gib formats a byte count in GB with one decimal.
func gib(b int64) string { return strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64) + " GB" }

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	in := s.settingsBase()
	if !readJSON(w, r.Body, &in) {
		return
	}
	if msg := validateSettings(in); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if msg := validateRAMDisk(in, s.pool.Memory()); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	before := settingValues(s.settings(r))
	metricsAudit, err := s.saveMetricsToken(in.MetricsToken)
	if err != nil {
		s.internalErr(w, r, http.StatusInternalServerError, "settings_save", "cannot save the settings", err)
		return
	}
	kv := settingValues(in)
	if err := s.saveSettings(kv); err != nil {
		s.internalErr(w, r, http.StatusInternalServerError, "settings_save", "cannot save the settings", err)
		return
	}
	if detail := joinNonEmpty("; ", changes(settingKeys, before, kv), metricsAudit); detail != "" {
		s.audit(r, "settings.update", "", detail)
	}
	// Applying may rebuild slots: it must not be cut short with the request.
	go s.applyPoolConfig(context.WithoutCancel(r.Context()))
	// The pool has not applied them yet: answer with what was saved, or the
	// UI shows the old values again.
	writeJSON(w, s.settingsOf(r, LoadPoolConfig(s.store, s.cfg.DataDir).WithDefaults()))
}

// settingsBase is what a PUT /api/settings body is decoded into: the fields
// added after the first release keep their current value when left out, so
// an older UI does not reset them.
func (s *Server) settingsBase() Settings {
	cur := s.pool.Config()
	return Settings{MinFreeDiskGB: cur.MinFreeDiskGB, ActionsCache: cur.ActionsCache, ActionsCacheGB: cur.ActionsCacheGB,
		ActionsCacheOwnerPct: cur.ActionsCacheOwnerPct, MemoryAdmission: cur.MemoryAdmission, MemoryReserveMB: cur.MemoryReserveMB,
		StrictSlots: cur.StrictSlots, RAMDiskGB: cur.RAMDiskGB}
}

// validateSettings returns why in cannot be saved, or "". Other values out
// of range are clamped by settingValues.
func validateSettings(in Settings) string {
	switch {
	case in.Slots < 1 || in.Slots > maxSlots:
		return fmt.Sprintf("parallel jobs must be between 1 and %d", maxSlots)
	case in.StrictSlots < pool.AutoStrictSlots || in.StrictSlots >= in.Slots:
		return "slots reserved for strict jobs must be -1 (auto) or between 0 and the number of parallel jobs minus one"
	case in.MemoryReserveMB < 0:
		return "the memory reserve cannot be negative"
	case in.RAMDiskGB < 0 || in.RAMDiskGB > maxRAMDiskGB:
		return fmt.Sprintf("the RAM disk per slot must be between 0 (off) and %d GB", maxRAMDiskGB)
	}
	if in.MetricsToken != nil {
		if tok := strings.TrimSpace(*in.MetricsToken); tok != "" && len(tok) < minMetricsToken {
			return fmt.Sprintf("the metrics token must be at least %d characters", minMetricsToken)
		}
	}
	return ""
}

// saveMetricsToken saves the metrics token of a settings request: nil keeps
// it, "" removes it. It returns what the audit log should say ("" for
// nothing).
func (s *Server) saveMetricsToken(tok *string) (string, error) {
	if tok == nil {
		return "", nil
	}
	if t := strings.TrimSpace(*tok); t != "" {
		if err := s.store.SetSecret(metricsTokenKey, t); err != nil {
			return "", fmt.Errorf("save the metrics token: %w", err)
		}
		return "metrics_token changed", nil
	}
	audit := ""
	if s.store.Get(metricsTokenKey, "") != "" {
		audit = "metrics_token removed"
	}
	if err := s.store.Set(metricsTokenKey, ""); err != nil {
		return "", fmt.Errorf("remove the metrics token: %w", err)
	}
	return audit, nil
}

// saveSettings stores the settings values kv, in settingKeys order.
func (s *Server) saveSettings(kv map[string]string) error {
	for _, k := range settingKeys {
		v, ok := kv[k]
		if !ok {
			continue
		}
		if err := s.store.Set(k, v); err != nil {
			return fmt.Errorf("save %s: %w", k, err)
		}
	}
	return nil
}

// applyPoolConfig applies the stored settings to the pool and tells the UI.
func (s *Server) applyPoolConfig(ctx context.Context) {
	if err := s.pool.Configure(ctx, LoadPoolConfig(s.store, s.cfg.DataDir)); err != nil {
		s.log.Error("apply settings", "error", err)
	}
	s.Notify()
}

// joinNonEmpty joins the non-empty parts with sep.
func joinNonEmpty(sep string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(x string) bool { return x == "" }), sep)
}
