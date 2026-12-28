package pending

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type testRequest struct {
	ID   string
	Kind string
}

type testResult struct {
	ID    string
	Value string
}

type testStore struct {
	store *Store[testRequest, testResult]
	wake  <-chan string
}

func newTestStore(t *testing.T, listLimit int, claimed bool) *testStore {
	t.Helper()
	woken := make(chan string, 32)
	store := NewStore[testRequest, testResult](Options[testResult]{
		ListLimit: listLimit,
		Claimed:   claimed,
		ResultID:  func(result testResult) string { return result.ID },
		Wake:      func(nodeID string) { woken <- nodeID },
	})
	return &testStore{store: store, wake: woken}
}

// startDo 在 goroutine 中开始一次等待；返回结果通道与「已登记」信号
// （register 完成后一定会调用 Wake，收到唤醒即可以下发）。
func (s *testStore) startDo(ctx context.Context, nodeID, id string, wait time.Duration) <-chan testOutcome {
	outcome := make(chan testOutcome, 1)
	go func() {
		result, err := s.store.Do(ctx, nodeID, id, testRequest{ID: id, Kind: "test"}, wait)
		outcome <- testOutcome{result: result, err: err}
	}()
	return outcome
}

type testOutcome struct {
	result testResult
	err    error
}

func (s *testStore) awaitRegistered(t *testing.T, nodeID string) {
	t.Helper()
	select {
	case got := <-s.wake:
		if got != nodeID {
			t.Fatalf("wake node %q, want %q", got, nodeID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("register did not wake the agent")
	}
}

func TestNewIDFormat(t *testing.T) {
	first, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		if !strings.HasPrefix(id, "req_") || len(id) != 20 {
			t.Fatalf("id %q is not req_<16 hex>", id)
		}
	}
	if first == second {
		t.Fatal("two generated ids are identical")
	}
}

func TestDeliverAnswersWaitingRequest(t *testing.T) {
	s := newTestStore(t, 5, false)
	outcome := s.startDo(context.Background(), "node-1", "req_a1", 5*time.Second)
	s.awaitRegistered(t, "node-1")

	items := s.store.Pending("node-1")
	if len(items) != 1 || items[0].Request.ID != "req_a1" {
		t.Fatalf("pending requests: %+v", items)
	}
	if items[0].Remaining <= 0 || items[0].Remaining > 5*time.Second {
		t.Fatalf("remaining %v outside the wait window", items[0].Remaining)
	}
	s.store.Deliver("node-1", []testResult{{ID: "req_a1", Value: "content"}})

	select {
	case got := <-outcome:
		if got.err != nil || got.result.Value != "content" {
			t.Fatalf("outcome %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deliver did not reach the waiting request")
	}
	if items := s.store.Pending("node-1"); len(items) != 0 {
		t.Fatalf("registry still holds %d entries after delivery", len(items))
	}
}

func TestDoTimesOut(t *testing.T) {
	s := newTestStore(t, 0, false)
	outcome := s.startDo(context.Background(), "node-1", "req_a1", 30*time.Millisecond)
	s.awaitRegistered(t, "node-1")

	select {
	case got := <-outcome:
		if !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("err %v, want ErrTimeout", got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting request never timed out")
	}
	if items := s.store.Pending("node-1"); len(items) != 0 {
		t.Fatal("timed-out request stays registered")
	}
}

func TestDoHonorsContextCancel(t *testing.T) {
	s := newTestStore(t, 0, false)
	ctx, cancel := context.WithCancel(context.Background())
	outcome := s.startDo(ctx, "node-1", "req_a1", 5*time.Second)
	s.awaitRegistered(t, "node-1")
	cancel()

	select {
	case got := <-outcome:
		if !errors.Is(got.err, ErrCanceled) {
			t.Fatalf("err %v, want ErrCanceled", got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelling the request never returned")
	}
}

func TestDefaultWaitAppliesWhenMissing(t *testing.T) {
	s := newTestStore(t, 0, false)
	outcome := s.startDo(context.Background(), "node-1", "req_a1", 0)
	s.awaitRegistered(t, "node-1")
	select {
	case <-outcome:
		t.Fatal("request without a wait value returned before the default window")
	case <-time.After(300 * time.Millisecond):
	}
	s.store.Close()
	select {
	case got := <-outcome:
		if !errors.Is(got.err, ErrClosed) {
			t.Fatalf("err %v, want ErrClosed", got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("closing the store never released the waiting request")
	}
}

func TestClaimedRequestIsDispatchedOnce(t *testing.T) {
	s := newTestStore(t, 5, true)
	outcome := s.startDo(context.Background(), "node-1", "req_a1", 5*time.Second)
	s.awaitRegistered(t, "node-1")

	// 未领取前的回报被忽略：有副作用的请求只在领取后执行一次。
	s.store.Deliver("node-1", []testResult{{ID: "req_a1", Value: "too-early"}})
	if items := s.store.Pending("node-1"); len(items) != 1 {
		t.Fatalf("pending after unclaimed deliver: %+v", items)
	}
	if items := s.store.Pending("node-1"); len(items) != 0 {
		t.Fatalf("claimed request was dispatched twice: %+v", items)
	}

	s.store.Deliver("node-1", []testResult{{ID: "req_a1", Value: "done"}})
	select {
	case got := <-outcome:
		if got.err != nil || got.result.Value != "done" {
			t.Fatalf("outcome %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("claimed deliver did not reach the waiting request")
	}
}

func TestUnclaimedRequestIsRedispatched(t *testing.T) {
	s := newTestStore(t, 5, false)
	outcome := s.startDo(context.Background(), "node-1", "req_a1", 5*time.Second)
	s.awaitRegistered(t, "node-1")

	// 幂等读取允许每个拉取轮次都拿到未完成的请求，直到回报到达。
	for round := 0; round < 2; round++ {
		if items := s.store.Pending("node-1"); len(items) != 1 {
			t.Fatalf("round %d pending: %+v", round, items)
		}
	}
	s.store.Deliver("node-1", []testResult{{ID: "req_a1", Value: "content"}})
	if got := <-outcome; got.err != nil || got.result.Value != "content" {
		t.Fatalf("outcome %+v", got)
	}
}

func TestPendingOrderAndListLimit(t *testing.T) {
	s := newTestStore(t, 2, false)
	if err := s.store.Push("node-1", "req_long", testRequest{ID: "req_long"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Push("node-1", "req_short", testRequest{ID: "req_short"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Push("node-2", "req_other", testRequest{ID: "req_other"}, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	items := s.store.Pending("node-1")
	if len(items) != 2 {
		t.Fatalf("want the two node requests capped by ListLimit, got %+v", items)
	}
	if items[0].Request.ID != "req_short" || items[1].Request.ID != "req_long" {
		t.Fatalf("requests not ordered by deadline: %+v", items)
	}
	if items[0].Remaining >= items[1].Remaining {
		t.Fatalf("remaining durations out of order: %+v", items)
	}
}

func TestDeliverIgnoresForeignResultsAndDropsExpired(t *testing.T) {
	s := newTestStore(t, 0, false)
	if err := s.store.Push("node-1", "req_a1", testRequest{ID: "req_a1"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Push("node-1", "req_expired", testRequest{ID: "req_expired"}, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	s.store.Deliver("node-2", []testResult{{ID: "req_a1", Value: "wrong node"}})
	s.store.Deliver("node-1", []testResult{{ID: "req_unknown", Value: "stale"}})
	time.Sleep(5 * time.Millisecond)
	items := s.store.Pending("node-1")
	if len(items) != 1 || items[0].Request.ID != "req_a1" {
		t.Fatalf("after foreign deliver and expiry sweep: %+v", items)
	}
}

func TestCloseRejectsNewRequests(t *testing.T) {
	s := newTestStore(t, 0, false)
	s.store.Close()
	if err := s.store.Push("node-1", "req_a1", testRequest{ID: "req_a1"}, time.Second); !errors.Is(err, ErrClosed) {
		t.Fatalf("push after close: %v", err)
	}
	if _, err := s.store.Do(context.Background(), "node-1", "req_a2", testRequest{ID: "req_a2"}, time.Second); !errors.Is(err, ErrClosed) {
		t.Fatalf("do after close: %v", err)
	}
}

// TestRepulseRewakesWhileWaiting 验证等待回报期间的周期性再唤醒：首次唤醒落在
// Agent 两次领取之间的空隙而丢失时，再唤醒仍能让请求被领取并回报，而不必等到
// 超时；请求结束后再唤醒停止，不留下泄漏的定时器。
func TestRepulseRewakesWhileWaiting(t *testing.T) {
	woken := make(chan string, 64)
	store := NewStore[testRequest, testResult](Options[testResult]{
		ListLimit: 5,
		Claimed:   false,
		ResultID:  func(result testResult) string { return result.ID },
		Wake: func(nodeID string) {
			select {
			case woken <- nodeID:
			default:
			}
		},
		RepulseInterval: 20 * time.Millisecond,
	})

	outcome := make(chan testOutcome, 1)
	go func() {
		result, err := store.Do(context.Background(), "node-1", "req_a1", testRequest{ID: "req_a1", Kind: "test"}, 2*time.Second)
		outcome <- testOutcome{result: result, err: err}
	}()

	// register 产生首次唤醒；其后周期性再唤醒持续到达，模拟丢失的唤醒被补上。
	deadline := time.After(2 * time.Second)
	wakes := 0
	for wakes < 3 {
		select {
		case got := <-woken:
			if got != "node-1" {
				t.Fatalf("wake node %q, want %q", got, "node-1")
			}
			wakes++
		case <-deadline:
			t.Fatalf("only %d wakes within the wait window, want repeated rewakes", wakes)
		}
	}

	// 再唤醒之后回报的结果仍然结束等待。
	store.Deliver("node-1", []testResult{{ID: "req_a1", Value: "done"}})
	select {
	case got := <-outcome:
		if got.err != nil || got.result.Value != "done" {
			t.Fatalf("outcome %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deliver after rewake did not reach the waiting request")
	}

	// 等待结束后不再产生唤醒：短暂观察窗口内唤醒计数保持不变。
	count := len(woken)
	time.Sleep(100 * time.Millisecond)
	if again := len(woken); again != count {
		t.Fatalf("rewake continued after the request ended: %d -> %d", count, again)
	}
}
