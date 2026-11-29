package scenario

import (
	"fmt"
	"time"

	"meshsim/internal/model"
)

// At 返回月初起算第 day 天 hour:min 的虚拟时间（导出自测核对使用）。
func (b *Builder) At(day int, hour, min int) time.Time {
	return b.at(day, hour, min)
}

// day/hour 从月初起算虚拟时间偏移。
func (b *Builder) at(day int, hour, min int) time.Time {
	t, _ := time.Parse(time.RFC3339, StartAt)
	return t.AddDate(0, 0, day).Add(time.Duration(hour)*time.Hour + time.Duration(min)*time.Minute)
}

// scheduleMonthEvents 安排整月（30 天虚拟时间）的全部事件。
// 所有随机选择都走固定种子的虚拟时钟 RNG，事件顺序和内容完全可复现。
func (b *Builder) scheduleMonthEvents() {
	b.scheduleTraffic()
	b.scheduleHealthFlaps()
	b.scheduleMigrations()
	b.scheduleConflicts()
	b.schedulePartitions()
	b.scheduleDrills()
	b.schedulePublishWithdraw()
}

// ---- 持续业务流量：每 35 个虚拟分钟一个节拍，每节拍 5 次调用 ----

func (b *Builder) scheduleTraffic() {
	end := b.at(MonthDays, 0, 0)
	var tick func(t time.Time)
	tick = func(t time.Time) {
		if !t.Before(end) {
			return
		}
		b.runTrafficTick(t)
		b.Clk.ScheduleLabel(t.Add(35*time.Minute), "tick", func() { tick(t.Add(35 * time.Minute)) })
	}
	b.Clk.ScheduleLabel(b.at(0, 0, 5), "tick", func() { tick(b.at(0, 0, 5)) })
}

// ParamPool 导出确定性入参池，供自测独立重放使用。
func ParamPool() []map[string]string {
	return paramPool
}

// paramPool 是确定性入参池：同入参的调用在台账里归并比对。
var paramPool = []map[string]string{
	{"q": "m31", "ra": "10.68", "dec": "41.27", "range": "60"},
	{"q": "m31", "ra": "10.68", "dec": "41.27", "range": "120"},
	{"q": "orion", "ra": "83.82", "dec": "-5.39", "range": "30"},
	{"q": "orion", "ra": "83.82", "dec": "-5.39", "range": "90"},
	{"q": "crab", "ra": "83.63", "dec": "22.01", "range": "45"},
	{"q": "sgr-a", "ra": "266.42", "dec": "-29.01", "range": "15"},
	{"q": "virgo", "ra": "187.70", "dec": "12.39", "range": "200"},
	{"q": "magellan", "ra": "80.14", "dec": "-69.76", "range": "180"},
}

func (b *Builder) runTrafficTick(t time.Time) {
	progs := b.State.Programs
	for k := 0; k < 5; k++ {
		prog := progs[b.Clk.Intn(len(progs))]
		dep := prog.Dependencies[b.Clk.Intn(len(prog.Dependencies))]
		params := paramPool[b.Clk.Intn(len(paramPool))]
		// Invoke 内部立即决策、按虚拟 RTT 延迟落记录，全部由时钟驱动。
		b.Eng.Invoke(prog.StationID, prog.ID, dep, params)
	}
}

// ---- 健康抖动：每天挑 2~4 个实例短暂不健康，随后自动恢复 ----

func (b *Builder) scheduleHealthFlaps() {
	for day := 0; day < MonthDays; day++ {
		n := 2 + b.Clk.Intn(3)
		for i := 0; i < n; i++ {
			hour := 2 + b.Clk.Intn(20)
			min := b.Clk.Intn(60)
			start := b.at(day, hour, min)
			durMin := 10 + b.Clk.Intn(50)
			b.Clk.Schedule(start, func() {
				inst := b.State.Instances[b.Clk.Intn(len(b.State.Instances))]
				b.State.SetHealthy(inst, false)
				b.Clk.Schedule(start.Add(time.Duration(durMin)*time.Minute), func() {
					// 实例可能已被迁移走；只在仍存在时恢复。
					for _, in := range b.State.Instances {
						if in.ID == inst.ID {
							b.State.SetHealthy(in, true)
						}
					}
				})
			})
		}
	}
}

// ---- 实例换机器：整月 24 次，每次把随机实例迁到同站另一台机器 ----

func (b *Builder) scheduleMigrations() {
	for i := 0; i < 24; i++ {
		day := b.Clk.Intn(MonthDays)
		t := b.at(day, 1+b.Clk.Intn(22), b.Clk.Intn(60))
		b.Clk.Schedule(t, func() {
			inst := b.State.Instances[b.Clk.Intn(len(b.State.Instances))]
			machines := b.machines[inst.StationID]
			newMachine := machines[b.Clk.Intn(len(machines))]
			if newMachine == inst.Machine {
				newMachine = machines[(b.Clk.Intn(len(machines))+1)%len(machines)]
			}
			newID := fmt.Sprintf("%s-mig-%03d", inst.Service, b.Clk.Int63n(100000))
			b.State.MigrateInstance(b.Clk.Now(), inst, newMachine, newID)
		})
	}
}

// ---- 端口/协议冲突注入（需求 3 的确定性验证用例）----

func (b *Builder) scheduleConflicts() {
	// 用例 1：第 3 天，coast 重新公开 telemetry-ingest，端口对不上；第 6 天收回恢复。
	b.injectConflict(3, 8, 0, "telemetry-ingest", "coast",
		func(p portProto) portProto { return portProto{p.port + 100, p.protocol} })
	b.expectResolve("telemetry-ingest", "coast", b.at(6, 9, 0))
	b.scheduleWithdrawAt("telemetry-ingest", "coast", b.at(6, 9, 0))

	// 用例 2：第 5 天，plateau 公开 config-center，协议对不上；第 8 天收回。
	b.injectConflict(5, 10, 30, "config-center", "plateau",
		func(p portProto) portProto { return portProto{p.port, opposite(p.protocol)} })
	b.scheduleWithdrawAt("config-center", "plateau", b.at(8, 11, 0))

	// 用例 3：第 7 天，hq 公开 calibration-svc，端口和协议都对不上；第 10 天收回。
	b.injectConflict(7, 14, 0, "calibration-svc", "hq",
		func(p portProto) portProto { return portProto{p.port + 77, opposite(p.protocol)} })
	b.scheduleWithdrawAt("calibration-svc", "hq", b.at(10, 15, 0))

	// 用例 4：第 12 天，coast 的 auth-svc 端口对不上，持续到月底（长期冲突，验证路由永不选冲突站）。
	b.injectConflict(12, 9, 15, "auth-svc", "coast",
		func(p portProto) portProto { return portProto{p.port + 500, p.protocol} })
}

func opposite(proto string) string {
	if proto == "grpc" {
		return "http"
	}
	return "grpc"
}

// injectConflict 在指定时刻先收回目标站原公开（若存在），再以错误的端口/协议重新公开。
func (b *Builder) injectConflict(day, hour, min int, service, station string, mutate func(portProto) portProto) {
	t := b.at(day, hour, min)
	b.Clk.Schedule(t, func() {
		now := b.Clk.Now()
		// 收回原有公开（忽略“本来就没公开”的情况）。
		_ = b.State.Withdraw(now, service, station)
		spec := mutate(canonicalSpec(service))
		owner := owners[b.Clk.Intn(len(owners))]
		pub := &model.Publication{
			Service: service, StationID: station,
			Port: spec.port, Protocol: spec.protocol,
			Owner:   owner,
			Purpose: "冲突注入测试公开（端口/协议与基准站不一致）",
			Example: "N/A", Params: "N/A",
		}
		_ = b.State.Publish(now, pub)

		// 记录预期，供自测断言冲突标记与说明字段。
		ec := expectConflict{Service: service, Station: station}
		base := canonicalSpec(service)
		ec.WantPort = spec.port != base.port
		ec.WantProto = spec.protocol != base.protocol
		b.ExpectConflicts = append(b.ExpectConflicts, ec)
	})
}

// expectResolve 仅用于自测：标记该冲突应在某时刻消失。
func (b *Builder) expectResolve(service, station string, t time.Time) {
	b.Clk.Schedule(t, func() { /* 占位：实际收回由 scheduleWithdrawAt 安排 */ })
}

func (b *Builder) scheduleWithdrawAt(service, station string, t time.Time) {
	b.Clk.Schedule(t, func() {
		_ = b.State.Withdraw(b.Clk.Now(), service, station)
		// 收回冲突公开后，若该站本应有同服务实例，按基准端口/协议重新公开，恢复一致。
		if len(b.State.InstancesOf(service, station, false)) > 0 {
			spec := canonicalSpec(service)
			_ = b.State.Publish(b.Clk.Now(), &model.Publication{
				Service: service, StationID: station,
				Port: spec.port, Protocol: spec.protocol,
				Owner: "王巡天", Purpose: "冲突消除后按基准端口/协议重新公开",
				Example: "调用参数同基准公开", Params: "q, ra, dec, range",
			})
		}
	})
}

// ---- 站间断网（双向链路分别控制）----

func (b *Builder) schedulePartitions() {
	cases := []struct {
		from, to                       string
		sDay, sHour, sMin              int
		durMin                         int
	}{
		// 高原站与总部之间双向断网 6 小时。
		{"plateau", "hq", 4, 9, 0, 360},
		{"hq", "plateau", 4, 9, 0, 360},
		// 沿海站与高原站之间双向断网 4 小时。
		{"coast", "plateau", 9, 13, 30, 240},
		{"plateau", "coast", 9, 13, 30, 240},
		// 总部到沿海单向断网 3 小时（另一方向保持连通，验证有向链路语义）。
		{"hq", "coast", 18, 2, 0, 180},
	}
	// 每个断网窗口配套一个“必然跨站”的探测服务：该服务只在链路对端站有实例，
	// 因此调用方一定走跨站公开，窗口内探测必然命中断网失败路径。
	probeService := map[string]string{
		"plateau->hq":     "star-catalog",      // 仅 hq 有实例
		"hq->plateau":     "spectrograph-ctrl", // 仅 plateau 有实例
		"coast->plateau":  "spectrograph-ctrl",
		"plateau->coast":  "radar-tracking",    // 仅 coast 有实例
		"hq->coast":       "radar-tracking",
	}
	for _, c := range cases {
		start := b.at(c.sDay, c.sHour, c.sMin)
		end := start.Add(time.Duration(c.durMin) * time.Minute)
		b.ExpectPartitions = append(b.ExpectPartitions,
			expectPartition{From: c.from, To: c.to, Start: start, End: end})
		b.Clk.Schedule(start, func() { b.State.SetPartition(c.from, c.to, true) })
		b.Clk.Schedule(end, func() { b.State.SetPartition(c.from, c.to, false) })

		svc := probeService[c.from+"->"+c.to]
		// 每 30 个虚拟分钟探测一次，全部落在窗口内（至少 6 次）。
		for probe := start.Add(10 * time.Minute); probe.Before(end); probe = probe.Add(30 * time.Minute) {
			t := probe
			b.Clk.Schedule(t, func() {
				b.Eng.Invoke(c.from, "probe-"+c.from, svc,
					map[string]string{"q": "partition-probe", "ra": "0", "dec": "0", "range": "1"})
			})
		}
	}
}

// ---- 演练（需求 2）：临时把某服务全部调用指到指定站，随后一键恢复 ----

func (b *Builder) scheduleDrills() {
	cases := []struct {
		service, station                string
		sDay, sHour, sMin, durMin       int
	}{
		{"weather-feed", "coast", 10, 10, 0, 180},
		{"telemetry-ingest", "plateau", 20, 14, 0, 240},
	}
	for _, c := range cases {
		start := b.at(c.sDay, c.sHour, c.sMin)
		end := start.Add(time.Duration(c.durMin) * time.Minute)
		b.ExpectDrills = append(b.ExpectDrills,
			expectDrill{Service: c.service, Station: c.station, Start: start, End: end})
		b.Clk.Schedule(start, func() {
			_ = b.State.SetDrill(b.Clk.Now(), c.service, c.station, "计划内灾备演练")
		})
		b.Clk.Schedule(end, func() { b.State.ClearDrill(b.Clk.Now(), c.service) })
	}
}

// ---- 服务公开/收回：演练服务目录随时间变化 ----

func (b *Builder) schedulePublishWithdraw() {
	// 第 14 天总部新公开一个服务，第 22 天收回（下线流程验证）。
	t1 := b.at(14, 10, 0)
	b.Clk.Schedule(t1, func() {
		svc := "deep-field-survey"
		// 先在总部补两个实例。
		for i := 0; i < 2; i++ {
			b.State.AddInstance(b.Clk.Now(), &model.Instance{
				ID:        fmt.Sprintf("inst-%s-hq-%d", svc, i+1),
				Service:   svc,
				StationID: "hq",
				Machine:   b.machines["hq"][i],
				Healthy:   true,
			})
		}
		b.State.ServiceMetas[svc] = &model.ServiceMeta{Name: svc, Compressible: true, PayloadKB: 36}
		_ = b.State.Publish(b.Clk.Now(), &model.Publication{
			Service: svc, StationID: "hq", Port: 6789, Protocol: "grpc",
			Owner: "赵光年", Purpose: "深场巡天临时数据服务",
			Example: "q=deepfield&range=300", Params: "q: 天区名; range: 覆盖范围(角分)",
		})
	})
	t2 := b.at(22, 16, 0)
	b.Clk.Schedule(t2, func() {
		_ = b.State.Withdraw(b.Clk.Now(), "deep-field-survey", "hq")
	})
}
