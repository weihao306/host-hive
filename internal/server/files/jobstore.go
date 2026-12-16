// 本文件提供内存作业登记表的公共部分：按 ID 索引、首次使用时启动过期清理循环、
// 关闭时不再接受新作业并把仍在登记的作业交回调用方收尾。具体作业类型只提供
// 过期判断和移除后的清理动作，索引、周期扫描和生命周期只在这里实现一次。
package files

import (
	"errors"
	"os"
	"sync"
	"time"
)

// errJobLimit 表示登记表中的作业数已达上限；调用方把它映射为 429。
var errJobLimit = errors.New("job registry limit reached")

type jobRegistry[T any] struct {
	interval time.Duration
	limit    int
	expired  func(*T, time.Time) bool
	drop     func(*T)

	mu     sync.Mutex
	items  map[string]*T
	stop   chan struct{}
	wg     sync.WaitGroup
	closed bool
}

func newJobRegistry[T any](interval time.Duration, limit int, expired func(*T, time.Time) bool, drop func(*T)) *jobRegistry[T] {
	return &jobRegistry[T]{interval: interval, limit: limit, expired: expired, drop: drop}
}

// ensure 创建登记表并按需启动过期清理循环；已关闭时返回 os.ErrClosed。
func (r *jobRegistry[T]) ensure() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ensureLocked()
}

// start 登记作业并在登记表的 WaitGroup 下启动它的 goroutine。已关闭返回
// os.ErrClosed，达到上限返回 errJobLimit；这两种情况都不会启动 work。
func (r *jobRegistry[T]) start(id string, job *T, work func()) error {
	r.mu.Lock()
	if err := r.ensureLocked(); err != nil {
		r.mu.Unlock()
		return err
	}
	if r.limit > 0 && len(r.items) >= r.limit {
		r.mu.Unlock()
		return errJobLimit
	}
	r.items[id] = job
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		work()
	}()
	return nil
}

func (r *jobRegistry[T]) get(id string) *T {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.items[id]
}

// remove 删除登记并调用 drop 清理作业留下的临时资源；只删除仍然指向同一个作业的登记。
func (r *jobRegistry[T]) remove(id string, job *T) {
	r.mu.Lock()
	if r.items[id] == job {
		delete(r.items, id)
	}
	r.mu.Unlock()
	if r.drop != nil {
		r.drop(job)
	}
}

// sweep 清理已超期的作业；过期判断由具体作业类型提供（它自己持有作业的锁）。
func (r *jobRegistry[T]) sweep(now time.Time) {
	r.mu.Lock()
	var ids []string
	var jobs []*T
	for id, job := range r.items {
		if r.expired != nil && r.expired(job, now) {
			ids = append(ids, id)
			jobs = append(jobs, job)
		}
	}
	r.mu.Unlock()
	for index, job := range jobs {
		r.remove(ids[index], job)
	}
}

// close 停止接受新作业并停止清理循环，返回仍在登记表中的作业；不等待作业结束。
func (r *jobRegistry[T]) close() []*T {
	r.mu.Lock()
	r.closed = true
	jobs := make([]*T, 0, len(r.items))
	for _, job := range r.items {
		jobs = append(jobs, job)
	}
	r.items = nil
	stop := r.stop
	r.stop = nil
	r.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	return jobs
}

// wait 等到已登记的作业和清理循环结束，只在 close 之后调用。
func (r *jobRegistry[T]) wait() {
	r.wg.Wait()
}

// ensureLocked 需要调用方持有 r.mu。
func (r *jobRegistry[T]) ensureLocked() error {
	if r.closed {
		return os.ErrClosed
	}
	if r.items == nil {
		r.items = make(map[string]*T)
	}
	if r.stop == nil {
		r.stop = make(chan struct{})
		r.wg.Add(1)
		stop := r.stop
		go func() {
			defer r.wg.Done()
			ticker := time.NewTicker(r.interval)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case now := <-ticker.C:
					r.sweep(now)
				}
			}
		}()
	}
	return nil
}
