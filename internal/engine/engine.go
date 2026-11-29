// Package engine 是模拟运行时：驱动调用事件、模拟跨站网络延迟/断网与压缩，
// 维护逐次调用记录和“同入参响应一致性”台账。
package engine

import (
	"sync"
	"time"

	"meshsim/internal/clock"
	"meshsim/internal/model"
	"meshsim/internal/payload"
)

// hashLedgerKey 用 (服务, 入参哈希) 归集所有成功调用的响应哈希，
// 自测据此证明：无论本地调用还是跨站调用，结果逐字节一致。
type hashLedgerKey struct {
	service    string
	paramsHash uint64
}

// Engine 持有虚拟时钟、全局状态和一致性台账。
type Engine struct {
	clk   *clock.Clock
	state *model.State

	mu       sync.Mutex // 仅保护 ledger（state 自带锁，clk 自带锁）
	ledger   map[hashLedgerKey]uint64
	mismatch int

	// 网页试调时回传最近一次响应体（常规虚拟流量只留字节数与哈希，不留正文）。
	lastRaw        []byte
	lastCompressed []byte

	// hook 在每次调用落统计时触发，headless 自测用它留存全量逐笔记录。
	hook func(*model.CallRecord)

	// 实时演示模式（虚拟时钟按倍速追赶墙上时间）。
	liveMu      sync.Mutex
	liveRunning bool
	stopCh      chan struct{}
	rate        int // 虚拟时间相对墙上时间的倍速
}

// New 创建引擎。
func New(clk *clock.Clock, st *model.State) *Engine {
	return &Engine{
		clk:    clk,
		state:  st,
		ledger: map[hashLedgerKey]uint64{},
		rate:   300,
	}
}

func (e *Engine) Clock() *clock.Clock { return e.clk }
func (e *Engine) State() *model.State { return e.state }

// HashMismatches 返回台账中发现的“同入参响应不一致”次数（自测必须为 0）。
func (e *Engine) HashMismatches() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mismatch
}

// SetHook 安装逐笔调用钩子（headless 自测留存全量记录用）。
func (e *Engine) SetHook(fn func(*model.CallRecord)) {
	e.mu.Lock()
	e.hook = fn
	e.mu.Unlock()
}

// Invoke 发起一次由虚拟时钟驱动的调用（模拟场景内的常规流量）。
// 决策立即完成；成功的调用在“虚拟耗时”结束后才落记录，
// 期间链路断开或实例迁移会导致调用失败。
func (e *Engine) Invoke(fromStation, callerProg, service string, params map[string]string) {
	dec := e.decide(fromStation, callerProg, service)
	start := e.clk.Now()

	rec := &model.CallRecord{
		Time:        start,
		CallerProg:  callerProg,
		FromStation: fromStation,
		Service:     service,
		ToStation:   dec.ToStation,
		CrossSite:   dec.CrossSite,
		ParamsHash:  payload.Hash([]byte(payload.CanonicalParams(params))),
	}

	if dec.Err != "" {
		rec.Success, rec.Err, rec.ErrDetail = false, dec.Err, dec.ErrDetail
		e.finish(rec, dec, params)
		return
	}

	// 计算本次调用的虚拟 RTT：跨站含链路延迟（带确定性抖动）+ 少量处理耗时。
	rtt := time.Duration(2+e.clk.Int63n(8)) * time.Millisecond
	if dec.CrossSite {
		link := e.state.Link(fromStation, dec.ToStation)
		rtt += e.clk.Jitter(link.Latency, link.Latency/10)
	}
	rec.RTT = rtt
	instanceID, machine := dec.Instance.ID, dec.Instance.Machine
	e.clk.AfterLabel(rtt, "invoke:"+callerProg+":"+service, func() {
		// 完成时刻复核：实例是否还在且健康（模拟换机器/故障）；
		// 跨站调用还要复核链路是否在飞行中断开。
		e.state.RLock()
		alive := false
		for _, in := range e.state.Instances {
			if in.ID == instanceID && in.Healthy {
				alive = true
				break
			}
		}
		linkDown := dec.CrossSite && e.state.Link(fromStation, dec.ToStation).Partition
		e.state.RUnlock()

		rec2 := *rec
		rec2.InstanceID = instanceID
		rec2.Machine = machine
		rec2.CrossSite = dec.CrossSite
		switch {
		case linkDown:
			rec2.Success, rec2.Err = false, model.ErrPartition
			rec2.ErrDetail = "调用在途时站间链路断开"
		case !alive:
			rec2.Success, rec2.Err = false, model.ErrNoHealthy
			rec2.ErrDetail = "实例在调用完成前换机器或变为不健康"
		default:
			rec2.Success = true
		}
		e.finish(&rec2, dec, params)
	})
}

// ImmediateInvoke 同步执行一次调用并立刻返回完整记录，供网页“试调一次”使用。
// 不走虚拟定时器，直接按当前状态计算 RTT 并生成真实响应内容。
// 返回值：调用记录、原始响应体、压缩后的响应体（未压缩时为 nil）。
func (e *Engine) ImmediateInvoke(fromStation, callerProg, service string,
	params map[string]string) (*model.CallRecord, []byte, []byte) {
	dec := e.decide(fromStation, callerProg, service)
	rec := &model.CallRecord{
		Time:        e.clk.Now(),
		CallerProg:  callerProg,
		FromStation: fromStation,
		Service:     service,
		ToStation:   dec.ToStation,
		CrossSite:   dec.CrossSite,
		ParamsHash:  payload.Hash([]byte(payload.CanonicalParams(params))),
	}
	if dec.Err != "" {
		rec.Success, rec.Err, rec.ErrDetail = false, dec.Err, dec.ErrDetail
		e.state.RecordCall(rec)
		e.mu.Lock()
		fn := e.hook
		e.mu.Unlock()
		if fn != nil {
			cp := *rec
			fn(&cp)
		}
		return rec, nil, nil
	}
	rec.InstanceID = dec.Instance.ID
	rec.Machine = dec.Instance.Machine
	rtt := 2 * time.Millisecond
	if dec.CrossSite {
		rtt += e.state.Link(fromStation, dec.ToStation).Latency
	}
	rec.RTT = rtt
	rec.Success = true
	e.fillPayload(rec, dec, params)
	e.checkLedger(rec)
	e.state.RecordCall(rec)
	e.mu.Lock()
	fn := e.hook
	e.mu.Unlock()
	if fn != nil {
		cp := *rec
		fn(&cp)
	}
	return rec, e.lastRaw, e.lastCompressed
}

// finish 为一次调用收尾：成功则生成载荷、压缩、台账核对，最后落统计并触发钩子。
func (e *Engine) finish(rec *model.CallRecord, dec Decision, params map[string]string) {
	if rec.Success {
		e.fillPayload(rec, dec, params)
		e.checkLedger(rec)
	}
	e.state.RecordCall(rec)
	e.mu.Lock()
	fn := e.hook
	e.mu.Unlock()
	if fn != nil {
		cp := *rec
		fn(&cp)
	}
}

// fillPayload 按服务元数据生成确定性响应，并模拟跨站压缩（需求 4）。
func (e *Engine) fillPayload(rec *model.CallRecord, dec Decision, params map[string]string) {
	meta, ok := e.state.ServiceMetas[rec.Service]
	sizeKB, compressible := 8, false
	if ok {
		sizeKB, compressible = meta.PayloadKB, meta.Compressible
	}
	raw := payload.Build(rec.Service, dec.ToStation, params, sizeKB)
	rec.RawBytes = len(raw)
	rec.ResponseHash = payload.Hash(raw)

	if rec.CrossSite && compressible {
		if gz, err := payload.Gzip(raw); err == nil {
			rec.CompressedBytes = len(gz)
			rec.Compressed = true
			e.lastRaw, e.lastCompressed = raw, gz
			return
		}
	}
	rec.CompressedBytes = len(raw)
	rec.Compressed = false
	e.lastRaw, e.lastCompressed = raw, nil
}

// checkLedger 把成功调用的响应哈希写入一致性台账：
// 同一 (服务, 入参) 第一次见到时登记；之后任何一次（本地或跨站）哈希不同即记一次不一致。
func (e *Engine) checkLedger(rec *model.CallRecord) {
	if !rec.Success {
		return
	}
	key := hashLedgerKey{service: rec.Service, paramsHash: rec.ParamsHash}
	e.mu.Lock()
	defer e.mu.Unlock()
	if want, ok := e.ledger[key]; ok {
		if want != rec.ResponseHash {
			e.mismatch++
			return
		}
	} else {
		e.ledger[key] = rec.ResponseHash
	}
}
