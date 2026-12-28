package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func newFirewallStateTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestAgentFirewallStateSeedsFromStore(t *testing.T) {
	// 启动播种：数据库最新记录成为进程内观测，且查询仍新鲜。
	store := newFirewallStateTestStore(t)
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateRunning, time.Now().Add(-10*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	state.seedFromStore(context.Background())
	got, fresh, err := state.ObserveState(context.Background())
	if err != nil || !fresh || got.State != types.FirewallStateRunning {
		t.Fatalf("ObserveState = %+v fresh=%v err=%v, want the seeded running state", got, fresh, err)
	}
}

func TestAgentFirewallStateSeedDoesNotOverwriteNewerObservation(t *testing.T) {
	// 播种不覆盖更新的观测：进程内已有观测时 seedFromStore 是空操作。
	store := newFirewallStateTestStore(t)
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateStopped, time.Now().Add(-10*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	state.PublishObservation(types.FirewallStateRunning, "")
	state.seedFromStore(context.Background())
	got, _, err := state.ObserveState(context.Background())
	if err != nil || got.State != types.FirewallStateRunning {
		t.Fatalf("ObserveState = %+v err = %v, want the newer in-memory observation kept", got, err)
	}
}

func TestAgentFirewallStateGetStatePrefersMemory(t *testing.T) {
	// 进程内观测优先于数据库：确认后的新状态立即可查，不被数据库旧记录覆盖。
	store := newFirewallStateTestStore(t)
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateStopped, time.Now().Add(-10*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	state.seedFromStore(context.Background())
	state.PublishObservation(types.FirewallStateRunning, "")
	got, err := state.GetState(context.Background())
	if err != nil || got.State != types.FirewallStateRunning {
		t.Fatalf("GetState = %+v err = %v, want the confirmed running state", got, err)
	}
}

func TestAgentFirewallStateWriterMergesToLatestObservation(t *testing.T) {
	// 写入按观测顺序合并：积压的多条观测只持久化最新一条，较旧的被跳过。
	store := newFirewallStateTestStore(t)
	state := NewAgentFirewallState("node_1", store)
	state.PublishObservation(types.FirewallStateRunning, "")
	state.PublishObservation(types.FirewallStateStopped, "")
	state.mu.Lock()
	obs := state.latest
	state.mu.Unlock()
	state.persist(context.Background(), obs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got, err := store.GetFirewallState(context.Background(), "node_1")
	if err != nil || got == nil || got.State != types.FirewallStateStopped {
		t.Fatalf("persisted = %+v err = %v, want the latest observation only", got, err)
	}
	if got.ObservedAt.IsZero() {
		t.Fatal("persisted observation lost its observation time")
	}
}

func TestAgentFirewallStatePersistLoopPersistsPublishedObservation(t *testing.T) {
	// 后台写入流程：发布观测唤醒写入，数据库最终记录该观测及其观测时间。
	store := newFirewallStateTestStore(t)
	state := NewAgentFirewallState("node_1", store)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go state.runPersistLoop(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	published := time.Now()
	state.PublishObservation(types.FirewallStateRunning, "")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, err := store.GetFirewallState(ctx, "node_1")
		if err == nil && got != nil && got.State == types.FirewallStateRunning {
			if got.ObservedAt.Before(published.Add(-time.Second)) || got.ObservedAt.After(time.Now().Add(time.Second)) {
				t.Fatalf("observed_at = %v, want the publish time", got.ObservedAt)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("published observation was not persisted by the background writer")
}

// blockingDetector 的 DetectState 阻塞在通道上直到释放：验证探测与确认交错时
// 观测顺序不被破坏。state 是释放后返回的状态。
type blockingDetector struct {
	entered chan struct{} // 容量 1：进入 DetectState 时发送一次
	release chan struct{}
	state   string
	err     error
}

func (d *blockingDetector) DetectState(ctx context.Context) (string, error) {
	select {
	case d.entered <- struct{}{}:
	default:
	}
	<-d.release
	return d.state, d.err
}

// fixedDetector 的 DetectState 立即返回固定结果。
type fixedDetector struct {
	state string
	err   error
}

func (d *fixedDetector) DetectState(ctx context.Context) (string, error) {
	return d.state, d.err
}

func TestAgentFirewallStateSyncDoesNotOverwriteNewerConfirmation(t *testing.T) {
	// 重叠采样不覆盖已确认的状态：周期探测读到 stopped 的同时启停确认发布
	// running，探测结束后 running 仍是最新观测，持久化后数据库同样是 running。
	store := newFirewallStateTestStore(t)
	state := NewAgentFirewallState("node_1", store)
	detector := &blockingDetector{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
		state:   types.FirewallStateStopped,
	}
	state.api = detector
	syncDone := make(chan error, 1)
	go func() { syncDone <- state.SyncState(context.Background()) }()
	<-detector.entered
	// 探测期间启停确认发布 running。
	state.PublishObservation(types.FirewallStateRunning, "")
	close(detector.release)
	if err := <-syncDone; err != nil {
		t.Fatalf("SyncState: %v", err)
	}
	got, _, err := state.ObserveState(context.Background())
	if err != nil || got.State != types.FirewallStateRunning {
		t.Fatalf("ObserveState = %+v err = %v, want the confirmed running state kept", got, err)
	}
	// 持久化最新观测后数据库同样是 running。
	state.mu.Lock()
	obs := state.latest
	state.mu.Unlock()
	state.persist(context.Background(), obs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	persisted, err := store.GetFirewallState(context.Background(), "node_1")
	if err != nil || persisted == nil || persisted.State != types.FirewallStateRunning {
		t.Fatalf("persisted = %+v err = %v, want running", persisted, err)
	}
}

func TestAgentFirewallStateSyncPublishesDetectedState(t *testing.T) {
	// 正常周期采样：探测结果发布为最新观测。
	store := newFirewallStateTestStore(t)
	state := NewAgentFirewallState("node_1", store)
	state.api = &fixedDetector{state: types.FirewallStateRunning}
	if err := state.SyncState(context.Background()); err != nil {
		t.Fatalf("SyncState: %v", err)
	}
	got, _, err := state.ObserveState(context.Background())
	if err != nil || got.State != types.FirewallStateRunning {
		t.Fatalf("ObserveState = %+v err = %v, want the detected running state", got, err)
	}
}

func TestAgentFirewallStateSyncFailurePublishesUnavailable(t *testing.T) {
	// 探测失败：发布 unavailable 观测并记录错误信息。
	store := newFirewallStateTestStore(t)
	state := NewAgentFirewallState("node_1", store)
	state.api = &fixedDetector{err: errors.New("systemctl show 探测不可用")}
	if err := state.SyncState(context.Background()); err == nil {
		t.Fatal("SyncState with a failing detector: want error")
	}
	got, _, err := state.ObserveState(context.Background())
	if err != nil || got.State != types.FirewallStateUnavailable || got.LastError == "" {
		t.Fatalf("ObserveState = %+v err = %v, want unavailable with lastError", got, err)
	}
}
