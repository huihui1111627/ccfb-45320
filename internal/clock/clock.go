// Package clock 提供模拟系统的虚拟时钟、定时器堆和确定性随机源。
// 所有事件都由虚拟时钟驱动，随机数全部来自固定种子的同一个 RNG；
// 同一虚拟时刻的定时器按全局 FIFO 序号排序触发。
// 因此同一种子下整个月的模拟过程（调用顺序、抖动、实例挑选）逐次可复现。
package clock

import (
	"container/heap"
	"math/rand"
	"sync"
	"time"
)

type timer struct {
	id    uint64
	seq   uint64 // 同一时刻的 FIFO 序号，保证定时器触发顺序确定
	at    time.Time
	fn    func()
	label string
	index int
}

type timerHeap []*timer

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if !h[i].at.Equal(h[j].at) {
		return h[i].at.Before(h[j].at)
	}
	return h[i].seq < h[j].seq
}
func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *timerHeap) Push(x interface{}) { t := x.(*timer); t.index = len(*h); *h = append(*h, t) }
func (h *timerHeap) Pop() interface{} {
	old := *h
	n := len(old)
	t := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return t
}

// Clock 是虚拟时钟。Now 只随 Advance 推进，不受墙上时间影响。
type Clock struct {
	mu  sync.Mutex
	now time.Time
	h   timerHeap
	seq uint64
	rng *rand.Rand
}

// New 创建虚拟时钟，start 为起始虚拟时间，seed 为全局唯一种子。
func New(start time.Time, seed int64) *Clock {
	c := &Clock{
		now: start,
		rng: rand.New(rand.NewSource(seed)),
	}
	heap.Init(&c.h)
	return c
}

// Now 返回当前虚拟时间。
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Schedule 在虚拟时间 at 执行 fn，返回定时器 ID（可 Cancel）。
func (c *Clock) Schedule(at time.Time, fn func()) uint64 {
	return c.ScheduleLabel(at, "", fn)
}

// ScheduleLabel 与 Schedule 相同，但给定时器打标签（便于在事件流中识别）。
func (c *Clock) ScheduleLabel(at time.Time, label string, fn func()) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	t := &timer{id: c.seq, seq: c.seq, at: at, fn: fn, label: label}
	heap.Push(&c.h, t)
	return t.id
}

// After 在虚拟时间经过 d 后执行 fn。
func (c *Clock) After(d time.Duration, fn func()) uint64 {
	c.mu.Lock()
	at := c.now.Add(d)
	c.mu.Unlock()
	return c.Schedule(at, fn)
}

// AfterLabel 与 After 相同，但带标签。
func (c *Clock) AfterLabel(d time.Duration, label string, fn func()) uint64 {
	c.mu.Lock()
	at := c.now.Add(d)
	c.mu.Unlock()
	return c.ScheduleLabel(at, label, fn)
}

// Cancel 取消一个尚未触发的定时器。
func (c *Clock) Cancel(id uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.h {
		if t.id == id {
			t.fn = nil
			heap.Remove(&c.h, t.index)
			return true
		}
	}
	return false
}

// Pending 返回尚未触发的定时器数量。
func (c *Clock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.h.Len()
}

// Advance 把虚拟时间推进到 target，按时间顺序触发所有 at <= target 的定时器。
// 回调执行期间会释放锁，因此回调内可以继续调度新定时器。
func (c *Clock) Advance(target time.Time) int {
	ran := 0
	for {
		c.mu.Lock()
		if c.h.Len() == 0 || c.h[0].at.After(target) {
			c.now = target
			c.mu.Unlock()
			return ran
		}
		t := heap.Pop(&c.h).(*timer)
		c.now = t.at
		fn := t.fn
		c.mu.Unlock()
		if fn != nil {
			fn()
			ran++
		}
	}
}

// ---- 确定性随机（全部经同一把锁，headless 单协程下调用顺序即确定顺序）----

func (c *Clock) Intn(n int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rng.Intn(n)
}

func (c *Clock) Int63n(n int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rng.Int63n(n)
}

func (c *Clock) Float64() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rng.Float64()
}

// Jitter 在 base 上叠加 [-jitter, +jitter] 的确定性抖动。
func (c *Clock) Jitter(base, jitter time.Duration) time.Duration {
	if jitter <= 0 {
		return base
	}
	c.mu.Lock()
	span := int64(jitter)*2 + 1
	raw := c.rng.Int63n(span)
	c.mu.Unlock()
	return base + time.Duration(raw-int64(jitter))
}

// Perm 返回 [0,n) 的确定性随机排列。
func (c *Clock) Perm(n int) []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rng.Perm(n)
}
