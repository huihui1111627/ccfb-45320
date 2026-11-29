package engine

import (
	"sort"

	"meshsim/internal/model"
)

// Decision 是一次路由决策的结果。
type Decision struct {
	Service     string             `json:"service"`
	ToStation   string             `json:"toStation"`
	Instance    *model.Instance    `json:"instance"`
	Publication *model.Publication `json:"publication"`
	CrossSite   bool               `json:"crossSite"`
	Reason      string             `json:"reason"` // 机器可读的路由理由，前端展示用
	Err         string             `json:"err"`    // 非空表示本次调用在发出前即失败
	ErrDetail   string             `json:"errDetail"`
}

// RouteFor 导出版的路由决策，供网页层查询“调用方当前把请求发到哪里”。
func (e *Engine) RouteFor(fromStation, callerProg, service string) Decision {
	return e.decide(fromStation, callerProg, service)
}

// decide 在当前状态下为 fromStation 的 callerProg 决定 service 的调用走向。
//
// 路由优先级：
//  1. 演练规则命中 → 强制指向演练站（站断/无实例则失败）
//  2. 本站存在该服务的健康实例 → 本地调用（配置不再写死对方地址，本地优先）
//  3. 服务没有任何有效公开 → NO_PUBLICATION
//  4. 基准公开站有健康实例且可达 → 指向基准站（冲突站永不被选）
//  5. 其它“公开有效且无冲突”的站有健康实例 → 选链路延迟最低的站
//  6. 都没有健康实例/不可达 → PARTITION 或 NO_HEALTHY_INST（失败记录仍写明目标站）
func (e *Engine) decide(fromStation, callerProg, service string) Decision {
	s := e.state
	d := Decision{Service: service}
	now := e.clk.Now()

	s.RLock()
	defer s.RUnlock()

	actives := s.ServicePublications(service, now)
	canonical := s.CanonicalPublication(service, now)

	// 2. 演练覆盖优先于一切（需求 2：把某服务的请求临时全部指到某一个站）：
	// 即使本站本地有实例，演练期间也必须强制发往演练站。
	if drill, ok := s.Drills[service]; ok {
		d.ToStation = drill.StationID
		d.CrossSite = drill.StationID != fromStation
		d.Reason = "DRILL_OVERRIDE"
		if l := s.Link(fromStation, drill.StationID); d.CrossSite && l.Partition {
			d.Err = model.ErrPartition
			d.ErrDetail = "演练目标站与本站链路断开"
			return d
		}
		healthy := s.InstancesOf(service, drill.StationID, true)
		if len(healthy) == 0 {
			d.Err = model.ErrDrillTarget
			d.ErrDetail = "演练目标站没有该服务的健康实例"
			return d
		}
		d.Instance = e.pickInstance(healthy)
		d.Publication = canonical
		return d
	}

	// 3. 本地优先：本站有健康实例直接本地调用（配置不再写死对方地址）。
	if locals := s.InstancesOf(service, fromStation, true); len(locals) > 0 {
		d.ToStation = fromStation
		d.Instance = e.pickInstance(locals)
		d.CrossSite = false
		d.Reason = "LOCAL_FIRST"
		return d
	}

	// 本地没有实例：必须依赖跨站公开。
	if len(actives) == 0 {
		d.Err = model.ErrNoPublication
		d.ErrDetail = "没有任何站公开该服务"
		return d
	}
	// 只剩冲突公开（基准站公开被收回后的极端情况由 recompute 保证不会发生；
	// 此处防御：基准缺失即全部不可路由）。
	if canonical == nil {
		d.Err = model.ErrConflict
		d.ErrDetail = "该服务的公开全部处于冲突状态"
		return d
	}

	// 4. 基准公开站。
	canHealthy := s.InstancesOf(service, canonical.StationID, true)
	canLink := s.Link(fromStation, canonical.StationID)
	canonicalReachable := canonical.StationID == fromStation || !canLink.Partition
	if len(canHealthy) > 0 && canonicalReachable {
		d.ToStation = canonical.StationID
		d.Instance = e.pickInstance(canHealthy)
		d.Publication = canonical
		d.CrossSite = canonical.StationID != fromStation
		d.Reason = "CANONICAL_PUBLICATION"
		return d
	}

	// 5. 其它有效且无冲突的公开站，按链路延迟最低挑选。
	type cand struct {
		st  string
		lat int64
	}
	cands := make([]cand, 0)
	for _, p := range actives {
		if p.IsConflict || p.StationID == canonical.StationID {
			continue
		}
		l := s.Link(fromStation, p.StationID)
		if l.Partition {
			continue
		}
		if len(s.InstancesOf(service, p.StationID, true)) == 0 {
			continue
		}
		cands = append(cands, cand{p.StationID, int64(l.Latency)})
	}
	if len(cands) > 0 {
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].lat != cands[j].lat {
				return cands[i].lat < cands[j].lat
			}
			return cands[i].st < cands[j].st
		})
		healthy := s.InstancesOf(service, cands[0].st, true)
		d.ToStation = cands[0].st
		d.Instance = e.pickInstance(healthy)
		d.CrossSite = true
		d.Reason = "NEAREST_HEALTHY_PUBLICATION"
		for _, p := range actives {
			if p.StationID == cands[0].st {
				d.Publication = p
				break
			}
		}
		return d
	}

	// 6. 无可达健康实例：区分断网与无实例，便于自测核对。
	// 即使失败也把“本来要发往的基准站”和跨站标记写进决策，
	// 这样失败记录仍可按 from->to 与断网窗口逐笔对账。
	d.ToStation = canonical.StationID
	d.CrossSite = canonical.StationID != fromStation
	if len(canHealthy) == 0 && len(s.HealthyStations(service)) == 0 {
		d.Err = model.ErrNoHealthy
		d.ErrDetail = "所有站都没有该服务的健康实例"
	} else if canLink.Partition {
		d.Err = model.ErrPartition
		d.ErrDetail = "与基准公开站链路断开，且无其它可达公开站"
	} else {
		d.Err = model.ErrNoHealthy
		d.ErrDetail = "公开站均无健康实例"
	}
	return d
}

// pickInstance 用确定性 RNG 在健康实例中挑一个（同种子下选择顺序可复现）。
func (e *Engine) pickInstance(list []*model.Instance) *model.Instance {
	if len(list) == 1 {
		return list[0]
	}
	return list[e.clk.Intn(len(list))]
}
