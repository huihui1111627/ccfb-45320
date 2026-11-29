// Package web 提供模拟系统的网页控制台：服务分布、路由走向、跨站流量、
// 三站地图、演练切换、链路通断/延迟控制、负责人查询与在线试调。
package web

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"sort"
	"time"

	"meshsim/internal/engine"
	"meshsim/internal/model"
	"meshsim/internal/scenario"
)

//go:embed static/*
var staticFS embed.FS

// Server 持有引擎与场景。
type Server struct {
	eng *engine.Engine
	b   *scenario.Builder
}

// Serve 构建场景、启动实时模拟并监听 HTTP。
func Serve(addr string) {
	b := scenario.Build()
	srv := &Server{eng: b.Eng, b: b}
	b.Eng.StartLive(300)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/snapshot", srv.handleSnapshot)
	mux.HandleFunc("/api/drill", srv.handleDrill)
	mux.HandleFunc("/api/link", srv.handleLink)
	mux.HandleFunc("/api/try", srv.handleTry)
	mux.HandleFunc("/api/rate", srv.handleRate)

	staticSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServer(http.FS(staticSub)))

	println("meshsim 网页控制台已启动: http://localhost" + addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		panic(err)
	}
}

// ---- 快照 DTO ----

type instDTO struct {
	ID        string    `json:"id"`
	Machine   string    `json:"machine"`
	Healthy   bool      `json:"healthy"`
	StartedAt time.Time `json:"startedAt"`
}

type pubDTO struct {
	StationID   string    `json:"stationId"`
	Port        int       `json:"port"`
	Protocol    string    `json:"protocol"`
	Owner       string    `json:"owner"`
	Purpose     string    `json:"purpose"`
	Example     string    `json:"example"`
	Params      string    `json:"params"`
	PublishedAt time.Time `json:"publishedAt"`
	IsCanonical bool      `json:"isCanonical"`
	IsConflict  bool      `json:"isConflict"`
	ConflictMsg string    `json:"conflictMsg"`
}

type serviceDTO struct {
	Name           string                 `json:"name"`
	Compressible   bool                   `json:"compressible"`
	PayloadKB      int                    `json:"payloadKb"`
	Instances      map[string][]instDTO   `json:"stationInstances"`
	Publications   map[string]pubDTO      `json:"stationPubs"`
	Canonical      string                 `json:"canonicalStation"`
	Consumers      map[string][]string    `json:"consumers"`
	LastChange     *model.ChangeEvent     `json:"lastChange"`
	Stats          *model.ServiceStats    `json:"stats"`
}

type routeDTO struct {
	ProgramID   string `json:"programId"`
	ProgramName string `json:"programName"`
	StationID   string `json:"stationId"`
	Service     string `json:"service"`
	Decision    engine.Decision `json:"decision"`
}

type snapshot struct {
	Now         string                       `json:"now"`
	Stations    []*model.Station             `json:"stations"`
	Links       []*model.LinkState           `json:"links"`
	Services    []*serviceDTO                `json:"services"`
	Routes      []routeDTO                   `json:"routes"`
	Global      model.Stats                  `json:"globalStats"`
	LinkStats   map[string]*model.Stats      `json:"linkStats"`
	Drills      map[string]*model.DrillOverride `json:"drills"`
	Changes     []*model.ChangeEvent         `json:"changes"`
	RecentCalls []*model.CallRecord          `json:"recentCalls"`
	Owners      []string                     `json:"owners"`
	Programs    []*model.Program             `json:"programs"`
}

func (s *Server) buildSnapshot() *snapshot {
	st := s.eng.State()
	now := s.eng.Clock().Now()

	st.RLock()
	snap := &snapshot{
		Now:       now.Format(time.RFC3339),
		Stations:  append([]*model.Station(nil), st.Stations...),
		Links:     make([]*model.LinkState, 0, len(st.Links)),
		Drills:    map[string]*model.DrillOverride{},
		LinkStats: map[string]*model.Stats{},
		Owners:    []string{},
		Programs:  append([]*model.Program(nil), st.Programs...),
	}
	for _, l := range st.Links {
		cp := *l
		snap.Links = append(snap.Links, &cp)
	}
	sort.Slice(snap.Links, func(i, j int) bool {
		if snap.Links[i].From != snap.Links[j].From {
			return snap.Links[i].From < snap.Links[j].From
		}
		return snap.Links[i].To < snap.Links[j].To
	})
	for k, d := range st.Drills {
		cp := *d
		snap.Drills[k] = &cp
	}
	snap.Global = st.GlobalStats()
	for k, v := range st.LinkStats() {
		cp := *v
		snap.LinkStats[k] = &cp
	}

	ownerSet := map[string]bool{}
	// 按服务聚合。
	svcNames := make([]string, 0, len(st.ServiceMetas))
	for name := range st.ServiceMetas {
		svcNames = append(svcNames, name)
	}
	sort.Strings(svcNames)

	for _, name := range svcNames {
		dto := &serviceDTO{
			Name:         name,
			Instances:    map[string][]instDTO{},
			Publications: map[string]pubDTO{},
			Consumers:    st.Consumers(name),
			LastChange:   st.LastChange(name),
		}
		if meta := st.ServiceMetas[name]; meta != nil {
			dto.Compressible, dto.PayloadKB = meta.Compressible, meta.PayloadKB
		}
		if ss, ok := st.ServiceStatsMap()[name]; ok {
			cp := *ss
			dto.Stats = &cp
		}
		for _, stn := range st.Stations {
			for _, in := range st.InstancesOf(name, stn.ID, false) {
				dto.Instances[stn.ID] = append(dto.Instances[stn.ID], instDTO{
					ID: in.ID, Machine: in.Machine, Healthy: in.Healthy, StartedAt: in.StartedAt,
				})
			}
		}
		for _, p := range st.ServicePublications(name, now) {
			dto.Publications[p.StationID] = pubDTO{
				StationID: p.StationID, Port: p.Port, Protocol: p.Protocol,
				Owner: p.Owner, Purpose: p.Purpose, Example: p.Example, Params: p.Params,
				PublishedAt: p.PublishedAt, IsCanonical: p.IsCanonical,
				IsConflict: p.IsConflict, ConflictMsg: p.ConflictMsg,
			}
			ownerSet[p.Owner] = true
			if p.IsCanonical {
				dto.Canonical = p.StationID
			}
		}
		snap.Services = append(snap.Services, dto)
	}
	for o := range ownerSet {
		snap.Owners = append(snap.Owners, o)
	}
	sort.Strings(snap.Owners)
	snap.Changes = st.RecentChanges(40)
	snap.RecentCalls = st.RecentCalls(60)
	programs := append([]*model.Program(nil), st.Programs...)
	st.RUnlock()

	// 路由表在锁外计算（每个决策内部自行取读锁）。
	for _, prog := range programs {
		// 只对“可跨站公开”的依赖计算路由，本地依赖同样计算以展示 LOCAL_FIRST。
		for _, dep := range prog.Dependencies {
			dec := s.eng.RouteFor(prog.StationID, prog.ID, dep)
			snap.Routes = append(snap.Routes, routeDTO{
				ProgramID: prog.ID, ProgramName: prog.Name,
				StationID: prog.StationID, Service: dep, Decision: dec,
			})
		}
	}
	return snap
}

// ---- HTTP handlers ----

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.buildSnapshot())
}

func (s *Server) handleDrill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string `json:"action"` // set | clear | clearAll
		Service  string `json:"service"`
		Station  string `json:"station"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	now := s.eng.Clock().Now()
	switch req.Action {
	case "set":
		if err := s.eng.State().SetDrill(now, req.Service, req.Station, req.Reason); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "clear":
		s.eng.State().ClearDrill(now, req.Service)
	case "clearAll":
		s.eng.State().ClearAllDrills(now)
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From      string `json:"from"`
		To        string `json:"to"`
		LatencyMs int64  `json:"latencyMs"`
		Partition *bool  `json:"partition"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	st := s.eng.State()
	if req.Partition != nil {
		st.SetPartition(req.From, req.To, *req.Partition)
	}
	if req.LatencyMs > 0 {
		cur := st.Link(req.From, req.To)
		st.SetLink(req.From, req.To, time.Duration(req.LatencyMs)*time.Millisecond, cur.Partition)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleTry(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FromStation string            `json:"fromStation"`
		ProgramID   string            `json:"programId"`
		Service     string            `json:"service"`
		Params      map[string]string `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rec, raw, gz := s.eng.ImmediateInvoke(req.FromStation, req.ProgramID, req.Service, req.Params)
	resp := map[string]interface{}{
		"record": rec,
	}
	if rec.Success {
		// 网页只回传前 2KB 预览，避免星表这类大响应刷爆页面；完整字节数在记录里。
		preview := raw
		if len(preview) > 2048 {
			preview = preview[:2048]
		}
		resp["rawPreview"] = string(preview)
		resp["rawLen"] = len(raw)
		if gz != nil {
			resp["compressedLen"] = len(gz)
		}
	}
	writeJSON(w, resp)
}

func (s *Server) handleRate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rate int `json:"rate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.eng.SetRate(req.Rate)
	writeJSON(w, map[string]int{"rate": req.Rate})
}
