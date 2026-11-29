// Package scenario 用固定种子构建自测场景：三个观测站、几十个服务、数百个实例，
// 以及跨越一个月虚拟时间的观测日程（服务公开/收回、实例换机器、站间断网、
// 端口协议冲突、演练切换、健康抖动和持续业务调用）。
package scenario

import (
	"fmt"
	"time"

	"meshsim/internal/clock"
	"meshsim/internal/engine"
	"meshsim/internal/model"
)

// 固定种子与固定起始时间：保证整套模拟逐次可复现。
const (
	Seed      int64     = 20261101
	StartAt             = "2026-11-01T00:00:00Z"
	MonthDays           = 30
)

// 三个观测站。
var stationDefs = []struct {
	id, name, region string
	x, y             float64
}{
	{"hq", "总部观测中心", "华北", 50, 22},
	{"plateau", "高原观测站", "青藏高原", 20, 70},
	{"coast", "沿海观测站", "东南沿海", 80, 66},
}

// svcSpec 描述一个服务的目录信息与实例分布（各站实例数，0 表示该站无实例）。
type svcSpec struct {
	Name         string
	PayloadKB    int
	Compressible bool
	Instances    map[string]int // station -> 实例数
}

// 36 个服务：10 个多站共享、12 个单站公开、14 个本站本地服务（每站若干）。
func serviceCatalog() []svcSpec {
	cat := []svcSpec{
		// ---- 多站共享（10 个，各站端口协议默认一致，冲突由日程事件注入）----
		{Name: "auth-svc", PayloadKB: 4, Compressible: false, Instances: map[string]int{"hq": 4, "plateau": 3, "coast": 3}},
		{Name: "obs-scheduler", PayloadKB: 6, Compressible: false, Instances: map[string]int{"hq": 3, "plateau": 2, "coast": 2}},
		{Name: "telemetry-ingest", PayloadKB: 32, Compressible: true, Instances: map[string]int{"hq": 5, "plateau": 4, "coast": 4}},
		{Name: "image-archive", PayloadKB: 64, Compressible: true, Instances: map[string]int{"hq": 6, "plateau": 3, "coast": 4}},
		{Name: "weather-feed", PayloadKB: 12, Compressible: true, Instances: map[string]int{"hq": 2, "plateau": 4, "coast": 4}},
		{Name: "data-pipeline", PayloadKB: 24, Compressible: true, Instances: map[string]int{"hq": 4, "coast": 3, "plateau": 2}},
		{Name: "log-collector", PayloadKB: 16, Compressible: true, Instances: map[string]int{"hq": 3, "plateau": 3, "coast": 3}},
		{Name: "config-center", PayloadKB: 8, Compressible: false, Instances: map[string]int{"hq": 4, "plateau": 2, "coast": 2}},
		{Name: "event-bus", PayloadKB: 10, Compressible: false, Instances: map[string]int{"hq": 3, "plateau": 3, "coast": 3}},
		{Name: "calibration-svc", PayloadKB: 20, Compressible: true, Instances: map[string]int{"plateau": 3, "coast": 2, "hq": 2}},

		// ---- 单站公开（12 个，只有一个站有实例，另外两站必须跨站调用）----
		{Name: "star-catalog", PayloadKB: 96, Compressible: true, Instances: map[string]int{"hq": 6}},       // 星表查询：大响应
		{Name: "orbit-ephemeris", PayloadKB: 48, Compressible: true, Instances: map[string]int{"hq": 4}},   // 星历计算
		{Name: "proposal-review", PayloadKB: 10, Compressible: false, Instances: map[string]int{"hq": 3}},  // 课题评审
		{Name: "spectrograph-ctrl", PayloadKB: 5, Compressible: false, Instances: map[string]int{"plateau": 4}}, // 高原站光谱仪控制
		{Name: "adaptive-optics", PayloadKB: 8, Compressible: false, Instances: map[string]int{"plateau": 3}},
		{Name: "interferometer", PayloadKB: 18, Compressible: true, Instances: map[string]int{"plateau": 3}},
		{Name: "domo-weather", PayloadKB: 6, Compressible: false, Instances: map[string]int{"plateau": 2}},
		{Name: "radar-tracking", PayloadKB: 28, Compressible: true, Instances: map[string]int{"coast": 4}},
		{Name: "marine-buoy", PayloadKB: 9, Compressible: false, Instances: map[string]int{"coast": 3}},
		{Name: "satellite-downlink", PayloadKB: 40, Compressible: true, Instances: map[string]int{"coast": 4}},
		{Name: "rfi-monitor", PayloadKB: 14, Compressible: true, Instances: map[string]int{"coast": 3}},
		{Name: "alert-gateway", PayloadKB: 6, Compressible: false, Instances: map[string]int{"hq": 3}},
	}
	// ---- 本站本地服务（14 个，不跨站公开）----
	local := []struct {
		st  string
		svc string
	}{
		{"hq", "report-generator"}, {"hq", "billing-svc"}, {"hq", "staff-portal"}, {"hq", "audit-trail"},
		{"plateau", "dome-control"}, {"plateau", "camera-local"}, {"plateau", "power-monitor"},
		{"plateau", "nitrogen-log"}, {"plateau", "site-journal"},
		{"coast", "antenna-park"}, {"coast", "salt-spray-sensor"}, {"coast", "harbor-relay"},
		{"coast", "vessel-log"}, {"coast", "tide-gauge"},
	}
	for _, l := range local {
		cat = append(cat, svcSpec{
			Name: l.svc, PayloadKB: 6, Compressible: false,
			Instances: map[string]int{l.st: 2 + (len(l.svc) % 3)},
		})
	}
	return cat
}

// 负责人名单（需求 1：公开服务必须登记负责人与用途）。
var owners = []string{"王巡天", "李星澜", "张云海", "陈远镜", "刘赤道", "赵光年"}

var purposes = map[string]string{
	"star-catalog":       "为各站观测程序提供天体星表查询，返回目标天区源表",
	"spectrograph-ctrl":  "高原站光谱仪远程控制与状态回传",
	"orbit-ephemeris":    "卫星与小行星轨道星历推算",
	"telemetry-ingest":   "汇聚各站望远镜实时遥测数据",
	"image-archive":      "观测影像归档与跨站检索下载",
	"weather-feed":       "三站气象数据汇总与观测窗口预报",
	"satellite-downlink": "沿海站卫星下行链路调度",
	"radar-tracking":     "沿海雷达目标跟踪数据服务",
}

// Builder 累积构建结果。
type Builder struct {
	Clk     *clock.Clock
	State   *model.State
	Eng     *engine.Engine
	Catalog []svcSpec

	// 预期冲突事件（service -> 冲突站 -> 冲突说明关键片段），供自测断言。
	ExpectConflicts []expectConflict
	// 计划的断网窗口，供自测重放核对（from,to,start,end）。
	ExpectPartitions []expectPartition
	// 计划的演练（service, 目标站, start, end）。
	ExpectDrills []expectDrill

	machines map[string][]string
}

type expectConflict struct {
	Service   string
	Station   string
	WantPort  bool // 期望冲突说明里包含端口信息
	WantProto bool
}

type expectPartition struct {
	From, To   string
	Start, End time.Time
}

type expectDrill struct {
	Service, Station string
	Start, End       time.Time
}

// Build 构建完整场景（不启动流量；流量由 ScheduleTraffic 安排，时钟由外部推进）。
func Build() *Builder {
	start, _ := time.Parse(time.RFC3339, StartAt)
	clk := clock.New(start, Seed)
	st := model.NewState()
	eng := engine.New(clk, st)
	b := &Builder{Clk: clk, State: st, Eng: eng, Catalog: serviceCatalog(), machines: map[string][]string{}}

	b.buildStations()
	b.buildLinks()
	b.buildServicesAndInstances()
	b.buildPrograms()
	b.initialPublications()
	b.scheduleMonthEvents()
	return b
}

func (b *Builder) buildStations() {
	for _, d := range stationDefs {
		b.State.Stations = append(b.State.Stations, &model.Station{
			ID: d.id, Name: d.name, Region: d.region, X: d.x, Y: d.y,
		})
		// 每站 10 台机器。
		for i := 1; i <= 10; i++ {
			b.machines[d.id] = append(b.machines[d.id], fmt.Sprintf("%s-node-%02d", d.id, i))
		}
	}
}

// buildLinks 初始化三站之间双向链路的基准延迟（单位毫秒，按地理距离给不同量级）。
func (b *Builder) buildLinks() {
	type pair struct{ a, z string; lat time.Duration }
	pairs := []pair{
		{"hq", "plateau", 42 * time.Millisecond},
		{"plateau", "hq", 42 * time.Millisecond},
		{"hq", "coast", 26 * time.Millisecond},
		{"coast", "hq", 26 * time.Millisecond},
		{"plateau", "coast", 55 * time.Millisecond},
		{"coast", "plateau", 55 * time.Millisecond},
	}
	for _, p := range pairs {
		b.State.SetLink(p.a, p.z, p.lat, false)
	}
}

// buildServicesAndInstances 建立服务目录和数百个实例，实例在各站机器上确定性散布。
func (b *Builder) buildServicesAndInstances() {
	now := b.Clk.Now()
	seq := 0
	for _, svc := range b.Catalog {
		b.State.ServiceMetas[svc.Name] = &model.ServiceMeta{
			Name: svc.Name, Compressible: svc.Compressible, PayloadKB: svc.PayloadKB,
		}
		for _, stDef := range stationDefs {
			n := svc.Instances[stDef.id]
			for i := 0; i < n; i++ {
				seq++
				// 确定性选机器：服务序号+实例序号派生，避免随机集中。
				machineIdx := (seq*7 + i*3) % 10
				in := &model.Instance{
					ID:        fmt.Sprintf("inst-%s-%s-%02d", svc.Name, stDef.id, i+1),
					Service:   svc.Name,
					StationID: stDef.id,
					Machine:   b.machines[stDef.id][machineIdx],
					StartedAt: now,
					Healthy:   true,
				}
				b.State.Instances = append(b.State.Instances, in)
			}
		}
	}
}

// buildPrograms 每站 7 个程序，程序依赖混合本地与跨站服务。
// 注意：必须按固定站序遍历，不能 range map——Go 的 map 遍历顺序是随机的，
// 会让 Programs 切片顺序在每次运行间漂移，进而破坏整个模拟的确定性。
func (b *Builder) buildPrograms() {
	type progDef struct {
		name string
		deps []string
	}
	progDefs := map[string][]progDef{
		"hq": {
			{"夜间观测编排器", []string{"obs-scheduler", "star-catalog", "orbit-ephemeris", "auth-svc", "weather-feed"}},
			{"数据归档作业", []string{"image-archive", "data-pipeline", "log-collector", "report-generator"}},
			{"遥测大屏", []string{"telemetry-ingest", "event-bus", "config-center", "staff-portal"}},
			{"课题管理后台", []string{"proposal-review", "star-catalog", "alert-gateway", "billing-svc"}},
			{"跨站调度代理", []string{"spectrograph-ctrl", "radar-tracking", "satellite-downlink", "event-bus"}},
			{"气象会商程序", []string{"weather-feed", "domo-weather", "marine-buoy", "rfi-monitor"}},
			{"审计巡检程序", []string{"audit-trail", "config-center", "auth-svc", "calibration-svc"}},
		},
		"plateau": {
			{"光谱采集程序", []string{"spectrograph-ctrl", "calibration-svc", "adaptive-optics", "auth-svc"}},
			{"圆顶自控程序", []string{"dome-control", "domo-weather", "weather-feed", "power-monitor"}},
			{"观测计划客户端", []string{"obs-scheduler", "star-catalog", "orbit-ephemeris", "site-journal"}},
			{"干涉测量程序", []string{"interferometer", "data-pipeline", "telemetry-ingest", "event-bus"}},
			{"影像回传程序", []string{"image-archive", "satellite-downlink", "log-collector", "camera-local"}},
			{"液氮运维程序", []string{"nitrogen-log", "alert-gateway", "config-center", "rfi-monitor"}},
			{"星表核对程序", []string{"star-catalog", "calibration-svc", "auth-svc", "weather-feed"}},
		},
		"coast": {
			{"雷达跟踪程序", []string{"radar-tracking", "orbit-ephemeris", "satellite-downlink", "auth-svc"}},
			{"浮标采集程序", []string{"marine-buoy", "weather-feed", "tide-gauge", "event-bus"}},
			{"天线场控程序", []string{"antenna-park", "satellite-downlink", "config-center", "harbor-relay"}},
			{"盐雾监测程序", []string{"salt-spray-sensor", "rfi-monitor", "log-collector", "vessel-log"}},
			{"观测申请客户端", []string{"proposal-review", "star-catalog", "obs-scheduler", "auth-svc"}},
			{"下行链路调度", []string{"satellite-downlink", "telemetry-ingest", "image-archive", "alert-gateway"}},
			{"射频干扰分析", []string{"rfi-monitor", "interferometer", "data-pipeline", "calibration-svc"}},
		},
	}
	// 按 stationDefs 的固定站序输出程序，保证确定性。
	for _, stDef := range stationDefs {
		for i, d := range progDefs[stDef.id] {
			b.State.Programs = append(b.State.Programs, &model.Program{
				ID:           fmt.Sprintf("prog-%s-%d", stDef.id, i+1),
				Name:         d.name,
				StationID:    stDef.id,
				Dependencies: d.deps,
			})
		}
	}
}

// portProto 是某服务公开时使用的端口/协议约定。
type portProto struct {
	port     int
	protocol string
}

// canonicalSpec 给每个需要跨站公开的服务一个基准端口/协议。
func canonicalSpec(svc string) portProto {
	base := 0
	for _, r := range svc {
		base += int(r)
	}
	port := 5000 + (base % 2000)
	proto := "grpc"
	if base%2 == 0 {
		proto = "http"
	}
	return portProto{port, proto}
}

// initialPublications 建立月初的公开状态：
// 多站共享服务由所有持有实例的站公开；单站公开服务由归属站公开；本地服务不公开。
func (b *Builder) initialPublications() {
	now := b.Clk.Now()
	ownerIdx := 0
	for _, svc := range b.Catalog {
		// 本地服务（只在一个站有且名称属于本地清单）不做跨站公开。
		stationsWithInstance := make([]string, 0)
		for _, d := range stationDefs {
			if svc.Instances[d.id] > 0 {
				stationsWithInstance = append(stationsWithInstance, d.id)
			}
		}
		if len(stationsWithInstance) == 1 && b.isLocalOnly(svc.Name) {
			continue
		}
		spec := canonicalSpec(svc.Name)
		owner := owners[ownerIdx%len(owners)]
		ownerIdx++
		purpose := purposes[svc.Name]
		if purpose == "" {
			purpose = fmt.Sprintf("%s 跨站共享服务", svc.Name)
		}
		for _, stID := range stationsWithInstance {
			pub := &model.Publication{
				Service:   svc.Name,
				StationID: stID,
				Port:      spec.port,
				Protocol:  spec.protocol,
				Owner:     owner,
				Purpose:   purpose,
				Example:   fmt.Sprintf("调用 %s：按服务参数说明传入入参即可发起一次真实试调", svc.Name),
				Params:    "q: 查询关键字; ra: 赤经(度); dec: 赤纬(度); range: 搜索范围(角分)",
			}
			_ = b.State.Publish(now, pub)
		}
	}
}

func (b *Builder) isLocalOnly(svc string) bool {
	for _, s := range b.Catalog {
		if s.Name == svc {
			n := 0
			for _, c := range s.Instances {
				if c > 0 {
					n++
				}
			}
			// 本地服务集中在单站；单站公开服务同样单站但不在本地清单里，
			// 用名称白名单区分。
			localNames := map[string]bool{
				"report-generator": true, "billing-svc": true, "staff-portal": true,
				"audit-trail": true, "dome-control": true, "camera-local": true,
				"power-monitor": true, "nitrogen-log": true, "site-journal": true,
				"antenna-park": true, "salt-spray-sensor": true, "harbor-relay": true,
				"vessel-log": true, "tide-gauge": true,
			}
			return n == 1 && localNames[svc]
		}
	}
	return false
}
