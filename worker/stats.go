package worker

// Stats 是 Worker Pool 当前运行状态，Queue 为近似瞬时值。
// Succeeded、Failed 和 Retries 是启动以来的累计值；Failed 只统计耗尽重试的任务。
type Stats struct {
	Workers   int    `json:"workers"`
	Queue     int    `json:"queue"`
	Active    int64  `json:"active"`
	Stopped   bool   `json:"stopped"`
	Succeeded uint64 `json:"succeeded"`
	Failed    uint64 `json:"failed"`
	Retries   uint64 `json:"retries"`
}

// Stats 返回 worker 数、当前排队、活跃任务、停止状态和累计执行次数，可用于监控与告警。
func (p *Pool) Stats() Stats {
	p.mu.RLock()
	stopped := p.started && !p.accepting
	p.mu.RUnlock()
	return Stats{
		Workers:   p.workers,
		Queue:     len(p.jobs),
		Active:    p.active.Load(),
		Stopped:   stopped,
		Succeeded: p.succeeded.Load(),
		Failed:    p.failed.Load(),
		Retries:   p.retries.Load(),
	}
}
