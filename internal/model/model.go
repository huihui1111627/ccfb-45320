// Package model 定义多集群服务网格模拟的核心数据结构与状态机：
// 集群（观测站）、服务实例、调用程序、服务公开、网络链路、调用记录等。
package model

import (
	"sort"
	"sync"
	"time"
)

// Station 表示一个观测站（一个容器集群）。
type Station struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region string `json:"region"`
	// 地图展示用的逻辑坐标（0~100），仅用于前端画示意图。
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Instance 是某个服务在某台机器上的一个容器实例。
type Instance struct {
	ID        string    `json:"id"`
	Service   string    `json:"service"`
	StationID string    `json:"stationId"`
	Machine   string    `json:"machine"`
	StartedAt time.Time `json:"startedAt"`
	Healthy   bool      `json:"healthy"`
}

// Program 是观测站里的一个程序，它声明/实际调用若干服务。
type Program struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	StationID string   `json:"stationId"`
	// 该程序依赖的服务名（不区分本地/跨站，由路由器决定实际走向）。
	Dependencies []string `json:"dependencies"`
}

// Publication 是一个站把本地服务公开给其它站的登记记录。
type Publication struct {
	ID          string    `json:"id"`
	Service     string    `json:"service"`
	StationID   string    `json:"stationId"`
	Port        int       `json:"port"`
	Protocol    string    `json:"protocol"`
	Owner       string    `json:"owner"`
	Purpose     string    `json:"purpose"`
	Example     string    `json:"example"`
	Params      string    `json:"params"`
	PublishedAt time.Time `json:"publishedAt"`
	WithdrawnAt time.Time `json:"withdrawnAt,omitempty"`
	// 以下字段由 RecomputeCanonical 维护。
	IsCanonical bool   `json:"isCanonical"`
	IsConflict  bool   `json:"isConflict"`
	ConflictMsg string `json:"conflictMsg,omitempty"`
}

// Active 表示该公开当前是否仍有效（未收回）。
func (p *Publication) Active(now time.Time) bool {
	return p.WithdrawnAt.IsZero() || p.WithdrawnAt.After(now)
}

// ServiceMeta 是一个逻辑服务的全局元数据（压缩开关等）。
type ServiceMeta struct {
	Name         string `json:"name"`
	Compressible bool   `json:"compressible"`
	// PayloadKB 为该服务一次典型返回的大小（KB），用于模拟大响应服务（如星表查询）。
	PayloadKB int `json:"payloadKb"`
}

// LinkState 是两个站之间一条有向网络链路的状态。
type LinkState struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Latency   time.Duration
	Partition bool `json:"partition"`
}

// MarshalJSON 让延迟以毫秒呈现，便于前端直接展示。
func (l LinkState) MarshalJSON() ([]byte, error) {
	return []byte(`{"from":"` + l.From + `","to":"` + l.To +
		`","latencyMs":` + itoa(int(l.Latency.Milliseconds())) +
		`,"partition":` + btoa(l.Partition) + `}`), nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func btoa(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// CallRecord 是一次服务调用的完整记录（自测核对与前端流量展示都基于它）。
type CallRecord struct {
	Seq         int       `json:"seq"`
	Time        time.Time `json:"time"`
	CallerProg  string    `json:"callerProg"`
	FromStation string    `json:"fromStation"`
	Service     string    `json:"service"`
	ToStation   string    `json:"toStation"`
	InstanceID  string    `json:"instanceId"`
	Machine     string    `json:"machine"`
	CrossSite   bool      `json:"crossSite"`
	// Success=false 时 Err 给出机器可读的失败原因。
	Success bool   `json:"success"`
	Err     string `json:"err,omitempty"`
	// ErrDetail 为人可读的失败说明。
	ErrDetail string `json:"errDetail,omitempty"`
	// RTT 为本次调用实际经历的虚拟耗时（含链路延迟）。
	RTT time.Duration `json:"-"`
	// RawBytes 为未压缩响应字节数；CompressedBytes 为实际跨站传输字节数。
	// 本地调用或不可压缩服务时 CompressedBytes == RawBytes。
	RawBytes        int `json:"rawBytes"`
	CompressedBytes int `json:"compressedBytes"`
	// ParamsHash 标识相同入参（FNV-1a），用于核对“同入参跨站/本地结果一致”。
	ParamsHash uint64 `json:"paramsHash"`
	// ResponseHash 为解压后响应内容的 FNV-1a。
	ResponseHash uint64 `json:"responseHash"`
	Compressed   bool   `json:"compressed"`
}

// MarshalJSON 自定义：RTT 以毫秒呈现。
func (r CallRecord) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 256)
	b = append(b, '{')
	b = append(b, `"seq":`...)
	b = append(b, itoa(r.Seq)...)
	b = append(b, `,"time":"`...)
	b = append(b, r.Time.Format(time.RFC3339)...)
	b = append(b, `","callerProg":"`...)
	b = append(b, r.CallerProg...)
	b = append(b, `","fromStation":"`...)
	b = append(b, r.FromStation...)
	b = append(b, `","service":"`...)
	b = append(b, r.Service...)
	b = append(b, `","toStation":"`...)
	b = append(b, r.ToStation...)
	b = append(b, `","instanceId":"`...)
	b = append(b, r.InstanceID...)
	b = append(b, `","machine":"`...)
	b = append(b, r.Machine...)
	b = append(b, `","crossSite":`...)
	b = append(b, btoa(r.CrossSite)...)
	b = append(b, `,"success":`...)
	b = append(b, btoa(r.Success)...)
	if r.Err != "" {
		b = append(b, `,"err":"`...)
		b = append(b, r.Err...)
		b = append(b, '"')
	}
	if r.ErrDetail != "" {
		b = append(b, `,"errDetail":"`...)
		b = append(b, r.ErrDetail...)
		b = append(b, '"')
	}
	b = append(b, `,"rttMs":`...)
	b = append(b, itoa(int(r.RTT.Milliseconds()))...)
	b = append(b, `,"rawBytes":`...)
	b = append(b, itoa(r.RawBytes)...)
	b = append(b, `,"compressedBytes":`...)
	b = append(b, itoa(r.CompressedBytes)...)
	b = append(b, `,"paramsHash":`...)
	b = append(b, uitoa(r.ParamsHash)...)
	b = append(b, `,"responseHash":`...)
	b = append(b, uitoa(r.ResponseHash)...)
	b = append(b, `,"compressed":`...)
	b = append(b, btoa(r.Compressed)...)
	b = append(b, '}')
	return b, nil
}

func uitoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ChangeEvent 记录拓扑/公开层面的变化（实例换机器、公开、收回、冲突变化），
// 供前端展示“每个服务最近一次变化是什么时候”。
type ChangeEvent struct {
	Time      time.Time `json:"time"`
	Service   string    `json:"service"`
	StationID string    `json:"stationId"`
	Kind      string    `json:"kind"`
	Detail    string    `json:"detail"`
}

// DrillOverride 是演练规则：把某服务所有站调用方的请求临时全部指到某站。
type DrillOverride struct {
	Service   string    `json:"service"`
	StationID string    `json:"stationId"`
	SetAt     time.Time `json:"setAt"`
	Reason    string    `json:"reason"`
}

// Stats 为按“调用站 → 目标站”聚合的流量统计，全部从逐条 CallRecord 累加而来，
// 自测时用它与重放的调用记录做逐笔对账。
type Stats struct {
	Attempts           int64 `json:"attempts"`
	Success            int64 `json:"success"`
	Failed             int64 `json:"failed"`
	RawBytes           int64 `json:"rawBytes"`
	CompressedBytes    int64 `json:"compressedBytes"`
	CrossAttempts      int64 `json:"crossAttempts"`
	CrossSuccess       int64 `json:"crossSuccess"`
	CrossRawBytes      int64 `json:"crossRawBytes"`
	CrossCompressed    int64 `json:"crossCompressed"`
	LocalAttempts      int64 `json:"localAttempts"`
	LocalSuccess       int64 `json:"localSuccess"`
}

// ServiceStats 是按服务维度的流量统计（前端“压缩前后跨站流量”使用）。
type ServiceStats struct {
	Service          string `json:"service"`
	CrossAttempts    int64  `json:"crossAttempts"`
	CrossSuccess     int64  `json:"crossSuccess"`
	CrossRawBytes    int64  `json:"crossRawBytes"`
	CrossCompressed  int64  `json:"crossCompressed"`
	LocalAttempts    int64  `json:"localAttempts"`
	LocalSuccess     int64  `json:"localSuccess"`
}

const ringCap = 500

type callRing struct {
	items []*CallRecord
	head  int
	count int
}

func newCallRing() *callRing { return &callRing{items: make([]*CallRecord, 0, ringCap)} }

func (r *callRing) add(rec *CallRecord) {
	if len(r.items) < ringCap {
		r.items = append(r.items, rec)
		r.count = len(r.items)
		return
	}
	r.items[r.head] = rec
	r.head = (r.head + 1) % ringCap
}

func (r *callRing) list() []*CallRecord {
	out := make([]*CallRecord, 0, r.count)
	if len(r.items) < ringCap {
		return append(out, r.items...)
	}
	for i := 0; i < ringCap; i++ {
		out = append(out, r.items[(r.head+i)%ringCap])
	}
	return out
}

// State 是整个模拟系统的全部可变状态，自带读写锁。
type State struct {
	mu sync.RWMutex

	Stations     []*Station               `json:"-"`
	Instances    []*Instance              `json:"-"`
	Programs     []*Program               `json:"-"`
	Publications []*Publication           `json:"-"`
	ServiceMetas map[string]*ServiceMeta  `json:"-"`
	Links        map[string]*LinkState    `json:"-"` // key: from->to
	Drills       map[string]*DrillOverride `json:"-"` // key: service

	changes []*ChangeEvent
	ring    *callRing
	seq     int

	// 全局与分维度累计统计（每次调用结束同步累加）。
	global    Stats
	byLink    map[string]*Stats        // from->to
	byService map[string]*ServiceStats
	// 记录被哪些站的哪些程序调用：service -> stationID -> set(programID)
	consumers map[string]map[string]map[string]bool
}

// NewState 创建空状态。
func NewState() *State {
	return &State{
		ServiceMetas: map[string]*ServiceMeta{},
		Links:        map[string]*LinkState{},
		Drills:       map[string]*DrillOverride{},
		changes:      make([]*ChangeEvent, 0, 2048),
		ring:         newCallRing(),
		byLink:       map[string]*Stats{},
		byService:    map[string]*ServiceStats{},
		consumers:    map[string]map[string]map[string]bool{},
	}
}

// Lock/Unlock 供引擎层需要多步原子操作时使用。
func (s *State) Lock()   { s.mu.Lock() }
func (s *State) Unlock() { s.mu.Unlock() }
func (s *State) RLock()   { s.mu.RLock() }
func (s *State) RUnlock() { s.mu.RUnlock() }

// ---- 基础查询 ----

func (s *State) Station(id string) *Station {
	for _, st := range s.Stations {
		if st.ID == id {
			return st
		}
	}
	return nil
}

// LinkKey 生成有向链路的 map key。
func LinkKey(from, to string) string { return from + "->" + to }

func (s *State) Link(from, to string) *LinkState {
	if l, ok := s.Links[LinkKey(from, to)]; ok {
		return l
	}
	return &LinkState{From: from, To: to}
}

// ActivePublications 返回当前未收回的公开（调用方需持锁）。
func (s *State) ActivePublications(now time.Time) []*Publication {
	out := make([]*Publication, 0, len(s.Publications))
	for _, p := range s.Publications {
		if p.Active(now) {
			out = append(out, p)
		}
	}
	return out
}

// ServicePublications 返回某服务当前全部有效公开，按“最早公开优先、其次站序”排序。
func (s *State) ServicePublications(service string, now time.Time) []*Publication {
	out := make([]*Publication, 0)
	for _, p := range s.Publications {
		if p.Service == service && p.Active(now) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].PublishedAt.Equal(out[j].PublishedAt) {
			return out[i].PublishedAt.Before(out[j].PublishedAt)
		}
		return out[i].StationID < out[j].StationID
	})
	return out
}

// InstancesOf 返回某服务在某站的健康/全部实例。
func (s *State) InstancesOf(service, stationID string, healthyOnly bool) []*Instance {
	out := make([]*Instance, 0)
	for _, in := range s.Instances {
		if in.Service != service || in.StationID != stationID {
			continue
		}
		if healthyOnly && !in.Healthy {
			continue
		}
		out = append(out, in)
	}
	return out
}

// HealthyStations 返回某服务当前存在健康实例的站。
func (s *State) HealthyStations(service string) []string {
	seen := map[string]bool{}
	for _, in := range s.Instances {
		if in.Service == service && in.Healthy {
			seen[in.StationID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ---- 变更历史 ----

func (s *State) AddChange(now time.Time, service, stationID, kind, detail string) {
	s.changes = append(s.changes, &ChangeEvent{
		Time: now, Service: service, StationID: stationID, Kind: kind, Detail: detail,
	})
}

// RecentChanges 返回最近 n 条变化（倒序）。
func (s *State) RecentChanges(n int) []*ChangeEvent {
	if n <= 0 || n > len(s.changes) {
		n = len(s.changes)
	}
	out := make([]*ChangeEvent, n)
	for i := 0; i < n; i++ {
		out[i] = s.changes[len(s.changes)-1-i]
	}
	return out
}

// LastChange 返回某服务最近一次变化（无则 nil）。
func (s *State) LastChange(service string) *ChangeEvent {
	for i := len(s.changes) - 1; i >= 0; i-- {
		if s.changes[i].Service == service {
			return s.changes[i]
		}
	}
	return nil
}

// ---- 调用记录与统计 ----

// RecordCall 登记一次调用：写环形缓冲、累加各维度统计、更新调用方集合。
func (s *State) RecordCall(rec *CallRecord) {
	s.seq++
	rec.Seq = s.seq
	s.ring.add(rec)

	g := &s.global
	g.Attempts++
	if rec.Success {
		g.Success++
	} else {
		g.Failed++
	}
	g.RawBytes += int64(rec.RawBytes)
	g.CompressedBytes += int64(rec.CompressedBytes)
	if rec.CrossSite {
		g.CrossAttempts++
		if rec.Success {
			g.CrossSuccess++
		}
		g.CrossRawBytes += int64(rec.RawBytes)
		g.CrossCompressed += int64(rec.CompressedBytes)
	} else {
		g.LocalAttempts++
		if rec.Success {
			g.LocalSuccess++
		}
	}

	key := LinkKey(rec.FromStation, rec.ToStation)
	lk, ok := s.byLink[key]
	if !ok {
		lk = &Stats{}
		s.byLink[key] = lk
	}
	lk.Attempts++
	if rec.Success {
		lk.Success++
	} else {
		lk.Failed++
	}
	lk.RawBytes += int64(rec.RawBytes)
	lk.CompressedBytes += int64(rec.CompressedBytes)

	ss, ok := s.byService[rec.Service]
	if !ok {
		ss = &ServiceStats{Service: rec.Service}
		s.byService[rec.Service] = ss
	}
	if rec.CrossSite {
		ss.CrossAttempts++
		if rec.Success {
			ss.CrossSuccess++
		}
		ss.CrossRawBytes += int64(rec.RawBytes)
		ss.CrossCompressed += int64(rec.CompressedBytes)
	} else {
		ss.LocalAttempts++
		if rec.Success {
			ss.LocalSuccess++
		}
	}

	if rec.CallerProg != "" {
		m, ok := s.consumers[rec.Service]
		if !ok {
			m = map[string]map[string]bool{}
			s.consumers[rec.Service] = m
		}
		ps, ok := m[rec.FromStation]
		if !ok {
			ps = map[string]bool{}
			m[rec.FromStation] = ps
		}
		ps[rec.CallerProg] = true
	}
}

// RecentCalls 返回最近 n 条调用记录（倒序）。
func (s *State) RecentCalls(n int) []*CallRecord {
	all := s.ring.list()
	if n <= 0 || n > len(all) {
		n = len(all)
	}
	out := make([]*CallRecord, n)
	for i := 0; i < n; i++ {
		out[i] = all[len(all)-1-i]
	}
	return out
}

func (s *State) GlobalStats() Stats                 { return s.global }
func (s *State) LinkStats() map[string]*Stats       { return s.byLink }
func (s *State) ServiceStatsMap() map[string]*ServiceStats { return s.byService }

// Consumers 返回某服务被哪些站的哪些程序调用。
func (s *State) Consumers(service string) map[string][]string {
	m := s.consumers[service]
	if m == nil {
		return map[string][]string{}
	}
	out := make(map[string][]string, len(m))
	for st, progs := range m {
		list := make([]string, 0, len(progs))
		for p := range progs {
			list = append(list, p)
		}
		sort.Strings(list)
		out[st] = list
	}
	return out
}
