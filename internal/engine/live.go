package engine

import (
	"time"
)

// StartLive 启动实时演示：每 100ms 墙上时间把虚拟时钟推进 100ms*rate，
// 期间正常触发定时器（常规调用、健康抖动、计划事件都会发生）。
func (e *Engine) StartLive(rate int) {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if e.liveRunning {
		e.rate = rate
		return
	}
	if rate <= 0 {
		rate = 300
	}
	e.rate = rate
	e.liveRunning = true
	e.stopCh = make(chan struct{})
	go e.liveLoop(e.stopCh)
}

// StopLive 停止实时演示。
func (e *Engine) StopLive() {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if !e.liveRunning {
		return
	}
	close(e.stopCh)
	e.liveRunning = false
}

// SetRate 调整倍速；rate<=0 表示暂停推进（定时器保留，恢复后继续）。
func (e *Engine) SetRate(rate int) {
	e.liveMu.Lock()
	e.rate = rate
	e.liveMu.Unlock()
}

func (e *Engine) LiveRate() int {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	return e.rate
}

func (e *Engine) liveLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			e.liveMu.Lock()
			rate := e.rate
			e.liveMu.Unlock()
			if rate <= 0 {
				continue
			}
			e.clk.Advance(e.clk.Now().Add(100 * time.Millisecond * time.Duration(rate)))
		}
	}
}
