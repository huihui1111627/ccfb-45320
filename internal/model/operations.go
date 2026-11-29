package model

import (
	"fmt"
	"sort"
	"time"
)

// 失败原因常量，自测按这些机器可读字符串核对。
const (
	ErrNoPublication = "NO_PUBLICATION"   // 目标服务没有任何有效公开
	ErrConflict      = "PUBLIC_CONFLICT"  // 唯一公开处于端口/协议冲突状态
	ErrNoHealthy     = "NO_HEALTHY_INST"  // 目标站没有健康实例
	ErrPartition     = "NETWORK_PARTITION" // 站间链路断开
	ErrDrillTarget   = "DRILL_TARGET_DOWN" // 演练指定的站无法提供该服务
)

// Publish 在某站登记一个对外公开服务，并重新计算该服务的“基准公开/冲突”状态。
// 规则（需求 3）：同一服务多站公开时，以最早公开的站为准（端口+协议为基准），
// 其余站端口或协议对不上的公开一律标为冲突，并写明对不上的字段。
func (s *State) Publish(now time.Time, p *Publication) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p.ID = fmt.Sprintf("pub-%d", len(s.Publications)+1)
	p.PublishedAt = now
	s.Publications = append(s.Publications, p)
	if _, ok := s.ServiceMetas[p.Service]; !ok {
		s.ServiceMetas[p.Service] = &ServiceMeta{Name: p.Service, PayloadKB: 8}
	}
	s.AddChange(now, p.Service, p.StationID, "publish",
		fmt.Sprintf("公开服务，端口 %d/%s，负责人 %s，用途：%s", p.Port, p.Protocol, p.Owner, p.Purpose))
	s.recomputeLocked(p.Service, now)
	return nil
}

// Withdraw 收回某站对某服务的公开；若收回的是基准站，则按时间顺序重新确立基准。
func (s *State) Withdraw(now time.Time, service, stationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *Publication
	for _, p := range s.Publications {
		if p.Service == service && p.StationID == stationID && p.Active(now) {
			target = p
			break
		}
	}
	if target == nil {
		return fmt.Errorf("站 %s 没有处于公开状态的服务 %s", stationID, service)
	}
	target.WithdrawnAt = now
	s.AddChange(now, service, stationID, "withdraw", "收回对外公开")
	s.recomputeLocked(service, now)
	return nil
}

// recomputeLocked 重算某服务全部有效公开的基准/冲突标记。调用方持锁。
func (s *State) recomputeLocked(service string, now time.Time) {
	actives := s.ServicePublications(service, now)
	// 先清空该服务相关标记。
	for _, p := range s.Publications {
		if p.Service == service && p.Active(now) {
			p.IsCanonical, p.IsConflict, p.ConflictMsg = false, false, ""
		}
	}
	if len(actives) == 0 {
		return
	}
	canonical := actives[0] // 已按 PublishedAt、StationID 排序，最早公开者为基准
	canonical.IsCanonical = true
	for _, p := range actives[1:] {
		problems := ""
		if p.Port != canonical.Port {
			problems = fmt.Sprintf("端口不一致：本站 %d，基准站(%s) %d", p.Port, canonical.StationID, canonical.Port)
		}
		if p.Protocol != canonical.Protocol {
			if problems != "" {
				problems += "；"
			}
			problems += fmt.Sprintf("协议不一致：本站 %s，基准站(%s) %s", p.Protocol, canonical.StationID, canonical.Protocol)
		}
		if problems != "" {
			p.IsConflict = true
			p.ConflictMsg = problems
			s.AddChange(now, service, p.StationID, "conflict", problems)
		}
	}
}

// CanonicalPublication 返回某服务当前的基准公开；无有效公开时返回 nil。
func (s *State) CanonicalPublication(service string, now time.Time) *Publication {
	for _, p := range s.ServicePublications(service, now) {
		if p.IsCanonical {
			return p
		}
	}
	return nil
}

// ConflictPublications 返回当前全部带冲突标记的有效公开。
func (s *State) ConflictPublications(now time.Time) []*Publication {
	out := make([]*Publication, 0)
	for _, p := range s.Publications {
		if p.Active(now) && p.IsConflict {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].StationID < out[j].StationID
	})
	return out
}

// ---- 实例运维 ----

// AddInstance 上线一个实例。
func (s *State) AddInstance(now time.Time, in *Instance) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in.StartedAt = now
	s.Instances = append(s.Instances, in)
	s.AddChange(now, in.Service, in.StationID, "instance-up",
		fmt.Sprintf("实例 %s 在机器 %s 上线", in.ID, in.Machine))
}

// MigrateInstance 把实例迁移到新机器（换机器即销毁旧实例、同站新建实例）。
func (s *State) MigrateInstance(now time.Time, old *Instance, newMachine, newID string) *Instance {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 标记旧实例移除。
	kept := s.Instances[:0]
	for _, in := range s.Instances {
		if in.ID != old.ID {
			kept = append(kept, in)
		}
	}
	s.Instances = kept

	nw := &Instance{
		ID: newID, Service: old.Service, StationID: old.StationID,
		Machine: newMachine, StartedAt: now, Healthy: true,
	}
	s.Instances = append(s.Instances, nw)
	s.AddChange(now, old.Service, old.StationID, "migrate",
		fmt.Sprintf("实例换机器：%s(%s) → %s(%s)", old.ID, old.Machine, newID, newMachine))
	return nw
}

// SetHealthy 改变实例健康状态；健康抖动不记入“服务变化”历史（只影响路由）。
func (s *State) SetHealthy(in *Instance, healthy bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in.Healthy = healthy
}

// ---- 演练规则（需求 2）----

// SetDrill 把某服务的全部调用临时指向指定站。
func (s *State) SetDrill(now time.Time, service, stationID, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Station(stationID) == nil {
		return fmt.Errorf("未知站点 %s", stationID)
	}
	s.Drills[service] = &DrillOverride{Service: service, StationID: stationID, SetAt: now, Reason: reason}
	s.AddChange(now, service, stationID, "drill-on",
		fmt.Sprintf("演练：全部调用临时指向 %s（%s）", stationID, reason))
	return nil
}

// ClearDrill 结束演练，路由恢复为按公开/就近规则计算的原状。
func (s *State) ClearDrill(now time.Time, service string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.Drills[service]; ok {
		delete(s.Drills, service)
		s.AddChange(now, service, d.StationID, "drill-off", "演练结束，路由恢复原状")
	}
}

// ClearAllDrills 一键恢复所有演练。
func (s *State) ClearAllDrills(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.Drills)
	for svc, d := range s.Drills {
		s.AddChange(now, svc, d.StationID, "drill-off", "演练结束，路由恢复原状")
		delete(s.Drills, svc)
	}
	return n
}

// ---- 网络链路（需求：可设延迟与断开）----

// SetLink 配置一条有向链路的延迟和通断。
func (s *State) SetLink(from, to string, latency time.Duration, partition bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.Links[LinkKey(from, to)]
	if !ok {
		l = &LinkState{From: from, To: to}
		s.Links[LinkKey(from, to)] = l
	}
	l.Latency = latency
	l.Partition = partition
}

// SetPartition 单独切换通断，保留原延迟。
func (s *State) SetPartition(from, to string, partition bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.Links[LinkKey(from, to)]; ok {
		l.Partition = partition
	}
}
