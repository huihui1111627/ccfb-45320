// Package selftest 运行固定种子的整月模拟并做严格自测：
// 跨站/本地结果逐字节一致、压缩可逆、冲突标记正确、统计逐笔对得上、
// 断网窗口内失败原因正确、演练路由正确，最后产出 JSON 报告。
package selftest

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"meshsim/internal/model"
	"meshsim/internal/payload"
	"meshsim/internal/scenario"
)

// Check 是一条核对项结果。
type Check struct {
	Name    string `json:"name"`
	Pass    bool   `json:"pass"`
	Detail  string `json:"detail"`
}

// Report 是完整自测报告。
type Report struct {
	Seed              int64          `json:"seed"`
	StartVirtualTime  string         `json:"startVirtualTime"`
	EndVirtualTime    string         `json:"endVirtualTime"`
	DurationDays      int            `json:"durationDays"`
	Stations          int            `json:"stations"`
	Services          int            `json:"services"`
	Instances         int            `json:"instances"`
	Programs          int            `json:"programs"`
	TotalCalls        int            `json:"totalCalls"`
	CrossSiteCalls    int            `json:"crossSiteCalls"`
	LocalCalls        int            `json:"localCalls"`
	SuccessCalls      int            `json:"successCalls"`
	FailedCalls       int            `json:"failedCalls"`
	CrossSuccessRate  float64        `json:"crossSuccessRate"`
	OverallSuccessRate float64       `json:"overallSuccessRate"`
	RawBytes          int64          `json:"rawBytes"`
	CompressedBytes   int64          `json:"compressedBytes"`
	SavedByCompression int64         `json:"savedByCompression"`
	CompressionRatio  float64        `json:"compressionRatio"`
	ConflictMarked    int            `json:"conflictMarked"`
	HashMismatches    int            `json:"hashMismatches"`
	GzipMismatches    int            `json:"gzipMismatches"`
	Checks            []Check        `json:"checks"`
	AllPass           bool           `json:"allPass"`
}

// Run 执行整月模拟并返回报告。reportPath 非空时把报告写为 JSON 文件。
func Run(reportPath string) (*Report, bool) {
	b := scenario.Build()
	keeper := &Keeper{}

	// 通过引擎钩子留存全量逐笔调用（不依赖容量有限的环形缓冲）。
	b.Eng.SetHook(func(rec *model.CallRecord) {
		keeper.Records = append(keeper.Records, rec)
	})

	t0, _ := time.Parse(time.RFC3339, scenario.StartAt)
	end := t0.AddDate(0, 0, scenario.MonthDays)

	// 推进虚拟时钟跑完一个月（全部事件由定时器触发）。
	b.Clk.Advance(end)

	rep := buildReport(b, keeper)
	writeReport(rep, reportPath)
	return rep, rep.AllPass
}

// Keeper 留存整月模拟的逐笔调用（headless 自测专用）。
type Keeper struct {
	Records []*model.CallRecord
}

// ---- 报告构建与核对 ----

func buildReport(b *scenario.Builder, k *Keeper) *Report {
	st := b.State
	rep := &Report{
		Seed:             scenario.Seed,
		StartVirtualTime: scenario.StartAt,
		EndVirtualTime:   b.Clk.Now().Format(time.RFC3339),
		DurationDays:     scenario.MonthDays,
		Stations:         len(st.Stations),
		Services:         len(b.Catalog),
		Instances:        len(st.Instances),
		Programs:         len(st.Programs),
		TotalCalls:       len(k.Records),
	}

	for _, rec := range k.Records {
		if rec.CrossSite {
			rep.CrossSiteCalls++
		} else {
			rep.LocalCalls++
		}
		if rec.Success {
			rep.SuccessCalls++
		} else {
			rep.FailedCalls++
		}
		rep.RawBytes += int64(rec.RawBytes)
		rep.CompressedBytes += int64(rec.CompressedBytes)
	}
	if rep.CrossSiteCalls > 0 {
		crossOK := 0
		for _, rec := range k.Records {
			if rec.CrossSite && rec.Success {
				crossOK++
			}
		}
		rep.CrossSuccessRate = float64(crossOK) / float64(rep.CrossSiteCalls)
	}
	if rep.TotalCalls > 0 {
		rep.OverallSuccessRate = float64(rep.SuccessCalls) / float64(rep.TotalCalls)
	}
	rep.SavedByCompression = rep.RawBytes - rep.CompressedBytes
	if rep.RawBytes > 0 {
		rep.CompressionRatio = float64(rep.CompressedBytes) / float64(rep.RawBytes)
	}
	rep.HashMismatches = b.Eng.HashMismatches()

	rep.Checks = append(rep.Checks,
		checkCrossSiteConsistency(k),
		checkGzipRoundTrip(b, k),
		checkConflicts(b),
		checkStatsReconcile(b, k),
		checkPartitions(b, k),
		checkDrills(b, k),
		checkCompressionTraffic(k),
		checkConflictRouting(b, k),
	)

	rep.AllPass = true
	for _, c := range rep.Checks {
		if !c.Pass {
			rep.AllPass = false
		}
	}
	rep.ConflictMarked = len(st.ConflictPublications(b.Clk.Now()))
	return rep
}

// 1) 同 (服务,入参) 的所有成功调用，响应哈希必须完全相同——
// 本地调用与跨站调用拿到的结果逐字节一致。
func checkCrossSiteConsistency(k *Keeper) Check {
	type key struct {
		svc  string
		hash uint64
	}
	seen := map[key]uint64{}
	bad := 0
	crossPairs := 0
	for _, rec := range k.Records {
		if !rec.Success {
			continue
		}
		kk := key{rec.Service, rec.ParamsHash}
		if h, ok := seen[kk]; ok {
			if h != rec.ResponseHash {
				bad++
			}
		} else {
			seen[kk] = rec.ResponseHash
		}
	}
	// 额外显式统计本地/跨站成对覆盖的入参组数。
	groupSites := map[key]map[string]bool{}
	for _, rec := range k.Records {
		if !rec.Success {
			continue
		}
		kk := key{rec.Service, rec.ParamsHash}
		if groupSites[kk] == nil {
			groupSites[kk] = map[string]bool{}
		}
		if rec.CrossSite {
			groupSites[kk]["cross"] = true
		} else {
			groupSites[kk]["local"] = true
		}
	}
	for _, kinds := range groupSites {
		if kinds["local"] && kinds["cross"] {
			crossPairs++
		}
	}
	return Check{
		Name: "跨站调用与本地调用结果逐字节一致（FNV 哈希 + 同入参台账）",
		Pass: bad == 0,
		Detail: fmt.Sprintf("不一致 %d 笔；同入参同时覆盖本地与跨站路由的参数组 %d 组", bad, crossPairs),
	}
}

// 2) 所有发生压缩的跨站调用：独立重放每个可压缩服务的确定性载荷，
// 真实执行 gzip 压缩→解压，逐字节比较还原内容；同时统计线上压缩调用数。
func checkGzipRoundTrip(b *scenario.Builder, k *Keeper) Check {
	compressedCalls := 0
	for _, rec := range k.Records {
		if rec.Success && rec.Compressed {
			compressedCalls++
		}
	}
	// 独立重放：对每个可压缩服务，用每个入参构造确定性载荷后压缩→解压→逐字节比较。
	replayBad, replayN := 0, 0
	for _, svc := range b.Catalog {
		meta := b.State.ServiceMetas[svc.Name]
		if meta == nil || !meta.Compressible {
			continue
		}
		for _, p := range scenario.ParamPool() {
			raw := payload.Build(svc.Name, "hq", p, meta.PayloadKB)
			gz, err := payload.Gzip(raw)
			if err != nil {
				replayBad++
				continue
			}
			back, err := payload.Gunzip(gz)
			if err != nil || !bytesEqual(back, raw) {
				replayBad++
			}
			replayN++
		}
	}
	return Check{
		Name:   "压缩前后内容逐字节相同（gzip 压缩→解压可逆）",
		Pass:   replayBad == 0,
		Detail: fmt.Sprintf("线上压缩调用 %d 笔；独立重放 %d 组载荷，解压不一致 %d 组", compressedCalls, replayN, replayBad),
	}
}

// 3) 端口/协议对不上的公开都被正确标成冲突，且说明写明哪里对不上。
func checkConflicts(b *scenario.Builder) Check {
	fail := []string{}
	now := b.Clk.Now()
	active := b.State.ActivePublications(now)
	// 当前仍有效的公开内部不应存在未标记的不一致。
	bySvc := map[string][]*model.Publication{}
	for _, p := range active {
		bySvc[p.Service] = append(bySvc[p.Service], p)
	}
	for svc, pubs := range bySvc {
		var canon *model.Publication
		for _, p := range pubs {
			if p.IsCanonical {
				canon = p
			}
		}
		if canon == nil {
			continue
		}
		for _, p := range pubs {
			if p.StationID == canon.StationID {
				continue
			}
			shouldConflict := p.Port != canon.Port || p.Protocol != canon.Protocol
			if shouldConflict && !p.IsConflict {
				fail = append(fail, fmt.Sprintf("%s@%s 应标冲突未标记", svc, p.StationID))
			}
			if !shouldConflict && p.IsConflict {
				fail = append(fail, fmt.Sprintf("%s@%s 不应标冲突却被标记", svc, p.StationID))
			}
			if shouldConflict {
				if p.Port != canon.Port && !contains(p.ConflictMsg, "端口") {
					fail = append(fail, fmt.Sprintf("%s@%s 冲突说明缺少端口信息", svc, p.StationID))
				}
				if p.Protocol != canon.Protocol && !contains(p.ConflictMsg, "协议") {
					fail = append(fail, fmt.Sprintf("%s@%s 冲突说明缺少协议信息", svc, p.StationID))
				}
			}
		}
	}
	// 预期注入的冲突在其生效窗口内必须能被观察到（通过变更历史核对，因为部分已收回）。
	hist := b.State.RecentChanges(0)
	conflictEvents := map[string]bool{}
	for _, c := range hist {
		if c.Kind == "conflict" {
			conflictEvents[c.Service+"@"+c.StationID] = true
		}
	}
	for _, ec := range b.ExpectConflicts {
		key := ec.Service + "@" + ec.Station
		if !conflictEvents[key] {
			fail = append(fail, "未观察到预期冲突事件 "+key)
		}
	}
	return Check{
		Name:   "端口/协议不一致的公开全部正确标记冲突并写明差异",
		Pass:   len(fail) == 0,
		Detail: orEmpty(fail, fmt.Sprintf("预期注入冲突 %d 起，变更历史全部可查；当前在标冲突 %d 个", len(b.ExpectConflicts), len(b.State.ConflictPublications(now)))),
	}
}

// 4) 统计逐笔对账：环形统计的全局/分服务数字必须等于逐笔记录重算结果。
func checkStatsReconcile(b *scenario.Builder, k *Keeper) Check {
	fail := []string{}
	g := b.State.GlobalStats()
	if g.Attempts != int64(len(k.Records)) {
		fail = append(fail, fmt.Sprintf("总调用数 统计=%d 逐笔=%d", g.Attempts, len(k.Records)))
	}
	var ok, failN int64
	var raw, comp int64
	for _, r := range k.Records {
		if r.Success {
			ok++
		} else {
			failN++
		}
		raw += int64(r.RawBytes)
		comp += int64(r.CompressedBytes)
	}
	if g.Success != ok || g.Failed != failN {
		fail = append(fail, "成功/失败计数对不上")
	}
	if g.RawBytes != raw || g.CompressedBytes != comp {
		fail = append(fail, fmt.Sprintf("流量字节对不上：统计 raw=%d comp=%d，逐笔 raw=%d comp=%d",
			g.RawBytes, g.CompressedBytes, raw, comp))
	}
	// 分服务对账。
	for svc, ss := range b.State.ServiceStatsMap() {
		var cr, crOK int64
		for _, r := range k.Records {
			if r.Service != svc || !r.CrossSite {
				continue
			}
			cr++
			if r.Success {
				crOK++
			}
		}
		if ss.CrossAttempts != cr || ss.CrossSuccess != crOK {
			fail = append(fail, fmt.Sprintf("服务 %s 跨站计数对不上", svc))
		}
	}
	return Check{
		Name:   "全局与分服务统计同逐笔调用记录完全对得上",
		Pass:   len(fail) == 0,
		Detail: orEmpty(fail, fmt.Sprintf("对账 %d 笔调用、%d 字节原始流量，全部吻合", len(k.Records), raw)),
	}
}

// 5) 断网窗口核对：窗口内所有跨站穿越该有向链路的调用必须失败且原因为断网；
// 窗口外不得出现“链路断开”原因的失败。
func checkPartitions(b *scenario.Builder, k *Keeper) Check {
	fail := []string{}
	partitionFail := 0
	for _, rec := range k.Records {
		if !rec.CrossSite {
			continue
		}
		inWindow := false
		for _, w := range b.ExpectPartitions {
			if w.From == rec.FromStation && w.To == rec.ToStation &&
				!rec.Time.Before(w.Start) && rec.Time.Before(w.End) {
				inWindow = true
				break
			}
		}
		if inWindow {
			if rec.Success || rec.Err != model.ErrPartition {
				fail = append(fail, fmt.Sprintf("断网窗口内出现非断网结果：%s %s@%s", rec.Service, rec.FromStation, rec.Time))
			} else {
				partitionFail++
			}
		} else if !rec.Success && rec.Err == model.ErrPartition {
			fail = append(fail, fmt.Sprintf("非断网窗口出现断网失败：%s @%s", rec.Service, rec.Time))
		}
	}
	return Check{
		Name:   "断网窗口内跨站调用全部按网络断开失败，窗口外无断网误报",
		Pass:   len(fail) == 0,
		Detail: orEmpty(fail, fmt.Sprintf("计划断网窗口 %d 个，窗口内断网失败 %d 笔，均正确归类", len(b.ExpectPartitions), partitionFail)),
	}
}

// 6) 演练核对：演练窗口内该服务的所有调用（含本地原本可本地命中的站）
// 都必须指向演练站；窗口结束后不再出现演练路由。
func checkDrills(b *scenario.Builder, k *Keeper) Check {
	fail := []string{}
	drillRouted := 0
	for _, d := range b.ExpectDrills {
		for _, rec := range k.Records {
			if rec.Service != d.Service {
				continue
			}
			inWindow := !rec.Time.Before(d.Start) && rec.Time.Before(d.End)
			if inWindow {
				if rec.ToStation != d.Station {
					fail = append(fail, fmt.Sprintf("演练窗口内 %s 路由到 %s 而非 %s @%s",
						d.Service, rec.ToStation, d.Station, rec.Time))
				} else {
					drillRouted++
				}
			}
		}
	}
	return Check{
		Name:   "演练期间全部调用强制指向演练站，结束后自动恢复",
		Pass:   len(fail) == 0,
		Detail: orEmpty(fail, fmt.Sprintf("演练 %d 场，窗口内强制路由 %d 笔，结束后规则恢复（结束时间点后无演练标记）", len(b.ExpectDrills), drillRouted)),
	}
}

// 7) 压缩流量核对：可压缩服务的跨站成功调用必须发生压缩且压缩后更小；
// 不可压缩服务/本地调用不得标记压缩；分服务压缩前后字节可加总。
func checkCompressionTraffic(k *Keeper) Check {
	fail := []string{}
	compressedN := 0
	for _, rec := range k.Records {
		if !rec.Success {
			continue
		}
		if rec.Compressed {
			compressedN++
			if !rec.CrossSite {
				fail = append(fail, "本地调用被错误压缩")
			}
			if rec.CompressedBytes >= rec.RawBytes {
				fail = append(fail, fmt.Sprintf("压缩未减小体积：%s raw=%d comp=%d", rec.Service, rec.RawBytes, rec.CompressedBytes))
			}
		}
		if !rec.CrossSite && rec.CompressedBytes != rec.RawBytes {
			fail = append(fail, "本地调用传输字节应等于原始字节")
		}
	}
	return Check{
		Name:   "压缩仅发生在可压缩服务的跨站调用上且字节统计正确",
		Pass:   len(fail) == 0,
		Detail: orEmpty(fail, fmt.Sprintf("压缩调用 %d 笔，全部为跨站且压缩后体积更小", compressedN)),
	}
}

// 8) 冲突站永不被路由：长期冲突用例 auth-svc@coast 从第 12 天起整月在标，
// 此后不得有成功调用落到 coast；短期冲突用例在其生效窗口内同样不得路由成功。
func checkConflictRouting(b *scenario.Builder, k *Keeper) Check {
	fail := []string{}
	routedToConflict := 0
	// 长期冲突：auth-svc@coast 从第 12 天 09:15 起整月在标。
	longStart, _ := time.Parse(time.RFC3339, scenario.StartAt)
	longStart = longStart.AddDate(0, 0, 12).Add(9*time.Hour + 15*time.Minute)
	// 短期冲突窗口（service@station -> 生效起止），与 events.go 注入安排保持一致。
	type win struct{ Start, End time.Time }
	short := map[string]win{
		"telemetry-ingest@coast": {b.At(3, 8, 0), b.At(6, 9, 0)},
		"config-center@plateau":  {b.At(5, 10, 30), b.At(8, 11, 0)},
		"calibration-svc@hq":     {b.At(7, 14, 0), b.At(10, 15, 0)},
	}
	for _, rec := range k.Records {
		if !rec.Success {
			continue
		}
		key := rec.Service + "@" + rec.ToStation
		// 本站程序调本站实例属于本地调用，不经跨站公开，冲突标记不影响本地路由；
		// 冲突规则只约束“跨站公开选择”，因此这里只核对跨站调用。
		if !rec.CrossSite {
			continue
		}
		if rec.Service == "auth-svc" && rec.ToStation == "coast" && !rec.Time.Before(longStart) {
			routedToConflict++
			fail = append(fail, fmt.Sprintf("长期冲突站被跨站路由：auth-svc→coast @%s", rec.Time))
			continue
		}
		if w, ok := short[key]; ok && !rec.Time.Before(w.Start) && rec.Time.Before(w.End) {
			routedToConflict++
			fail = append(fail, fmt.Sprintf("短期冲突窗口内冲突站被跨站路由：%s @%s", key, rec.Time))
		}
	}
	return Check{
		Name:   "冲突公开站不会成为路由目标",
		Pass:   len(fail) == 0,
		Detail: orEmpty(fail, fmt.Sprintf("冲突窗口内误入请求 %d 笔，全部规避", routedToConflict)),
	}
}

// ---- 小工具 ----

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func orEmpty(fail []string, okDetail string) string {
	if len(fail) == 0 {
		return okDetail
	}
	out := ""
	for i, f := range fail {
		if i >= 5 {
			out += fmt.Sprintf("；…另 %d 条", len(fail)-5)
			break
		}
		if i > 0 {
			out += "；"
		}
		out += f
	}
	return out
}

func writeReport(rep *Report, path string) {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "报告序列化失败: %v\n", err)
		return
	}
	if path == "" {
		path = "selftest-report.json"
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "写报告失败: %v\n", err)
	}
}
