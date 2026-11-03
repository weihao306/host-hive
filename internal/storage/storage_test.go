package storage

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"host-hive/pkg/types"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func testNode() types.Node {
	return types.Node{
		ID:             "local",
		Name:           "测试节点",
		Hostname:       "node-01",
		IP:             "192.168.10.2",
		ConnectionType: "local",
		Status:         "online",
		OS:             "Fedora Linux",
		Arch:           "amd64",
		Capabilities:   []string{"metrics", "websites"},
		Nginx:          types.Nginx{InstallMethods: []string{}},
		Metrics: types.Metrics{
			CPUCount:      8,
			CPUModel:      "Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz",
			CPUMHz:        3000,
			LoadAverage:   []float64{0.25, 0.5, 0.75},
			UptimeSeconds: 3600,
			MemoryTotal:   16 << 30,
			MemoryUsed:    8 << 30,
			DiskTotal:     512 << 30,
			DiskUsed:      128 << 30,
		},
	}
}

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host-hive.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return store, path
}

func TestSaveNodeRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	want := testNode()

	if err := store.SaveNode(ctx, want); err != nil {
		t.Fatalf("save node: %v", err)
	}

	got, err := store.GetNode(ctx, want.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("node round trip:\n got = %#v\nwant = %#v", got, want)
	}

	nodes, err := store.ListNodes(ctx)
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(nodes) != 1 || !reflect.DeepEqual(nodes[0], want) {
		t.Fatalf("list nodes = %#v, want %#v", nodes, want)
	}
}

func TestAgentTaskRunningUpdateIsIdempotentAndStaleRecovery(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	started := time.Now().UTC().Add(-11 * time.Minute)
	task := AgentTask{ID: "stale-task", NodeID: "agent-test", Type: "nginx.install", Method: types.NginxInstallMethodPackageManager, Status: "running", CreatedAt: started, StartedAt: &started}
	if err := store.db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAgentTask(ctx, task.NodeID, task.ID, "running", ""); err != nil {
		t.Fatalf("idempotent running update: %v", err)
	}
	if err := store.FailStaleAgentTask(ctx, task.NodeID, task.ID, 10*time.Minute); err != nil {
		t.Fatalf("fail stale task: %v", err)
	}
	got, err := store.GetAgentTask(ctx, task.NodeID, task.ID)
	if err != nil || got.Status != "failed" || got.FinishedAt == nil {
		t.Fatalf("recovered task = %#v, error = %v", got, err)
	}
}

func TestCreateNginxServiceTask(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	agentNode := func(id string, installed bool, methods []string) types.Node {
		return types.Node{
			ID:             id,
			Name:           id,
			Hostname:       id,
			ConnectionType: "agent",
			Status:         "online",
			Capabilities:   []string{},
			Nginx:          types.Nginx{Installed: installed, InstallMethods: methods},
		}
	}

	t.Run("rejects unknown service task types", func(t *testing.T) {
		if err := store.SaveNode(ctx, agentNode("agent-unknown", true, nil)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateNginxServiceTask(ctx, "agent-unknown", "nginx.exploit"); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("error = %v, want ErrTaskConflict", err)
		}
	})

	t.Run("requires installed nginx", func(t *testing.T) {
		if err := store.SaveNode(ctx, agentNode("agent-missing", false, nil)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateNginxServiceTask(ctx, "agent-missing", "nginx.stop"); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("error = %v, want ErrTaskConflict", err)
		}
	})

	t.Run("queues stop restart reload", func(t *testing.T) {
		if err := store.SaveNode(ctx, agentNode("agent-ops", true, nil)); err != nil {
			t.Fatal(err)
		}
		for _, taskType := range []string{"nginx.stop", "nginx.restart", "nginx.reload"} {
			task, err := store.CreateNginxServiceTask(ctx, "agent-ops", taskType)
			if err != nil {
				t.Fatalf("create %s: %v", taskType, err)
			}
			if task.Type != taskType || task.Status != "queued" || task.Method != "" {
				t.Fatalf("task = %#v", task)
			}
			// 标记完成，避免与下一个任务冲突。
			if err := store.db.Model(&AgentTask{}).Where("id = ?", task.ID).Update("status", "succeeded").Error; err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("uninstall requires package manager support", func(t *testing.T) {
		if err := store.SaveNode(ctx, agentNode("agent-nopm", true, []string{})); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateNginxServiceTask(ctx, "agent-nopm", "nginx.uninstall"); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("error = %v, want ErrTaskConflict", err)
		}
		if err := store.SaveNode(ctx, agentNode("agent-pm", true, []string{types.NginxInstallMethodPackageManager})); err != nil {
			t.Fatal(err)
		}
		task, err := store.CreateNginxServiceTask(ctx, "agent-pm", "nginx.uninstall")
		if err != nil || task.Type != "nginx.uninstall" {
			t.Fatalf("task = %#v, err = %v", task, err)
		}
	})

	t.Run("conflicts with pending nginx task", func(t *testing.T) {
		if err := store.SaveNode(ctx, agentNode("agent-busy", true, nil)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateNginxServiceTask(ctx, "agent-busy", "nginx.stop"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateNginxServiceTask(ctx, "agent-busy", "nginx.reload"); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("error = %v, want ErrTaskConflict", err)
		}
		if _, err := store.CreateNginxStartTask(ctx, "agent-busy"); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("start task error = %v, want ErrTaskConflict", err)
		}
	})

	t.Run("rejects unknown node", func(t *testing.T) {
		if _, err := store.CreateNginxServiceTask(ctx, "agent-absent", "nginx.stop"); !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("error = %v, want ErrNodeNotFound", err)
		}
	})
}

func TestFailStaleAgentTaskRejectsRecentAndMissingTasks(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	started := time.Now().UTC()
	task := AgentTask{ID: "recent-task", NodeID: "agent-test", Type: "nginx.install", Method: types.NginxInstallMethodPackageManager, Status: "running", CreatedAt: started, StartedAt: &started}
	if err := store.db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.FailStaleAgentTask(ctx, task.NodeID, task.ID, 10*time.Minute); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("recent task error = %v, want conflict", err)
	}
	if err := store.FailStaleAgentTask(ctx, task.NodeID, "missing", 10*time.Minute); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing task error = %v, want not found", err)
	}
}

func TestAgentHeartbeatTimeoutMarksNodeOffline(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()
	node.ID = "agent_amlma-01"
	node.ConnectionType = "agent"
	if err := store.SaveAgentNode(ctx, node); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	stale := Timestamp{Time: time.Now().UTC().Add(-2 * time.Minute)}
	if err := store.db.Model(&Node{}).Where("id = ?", node.ID).Update("last_seen_at", stale).Error; err != nil {
		t.Fatalf("age agent heartbeat: %v", err)
	}

	got, err := store.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("get stale agent: %v", err)
	}
	if got.Status != "failed" {
		t.Fatalf("agent status = %q, want failed", got.Status)
	}
}

func TestAgentHeartbeatStatusLevels(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()
	node.ID = "agent-status-levels"
	node.ConnectionType = "agent"
	if err := store.SaveAgentNode(ctx, node); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	for _, tc := range []struct {
		name string
		age  time.Duration
		want string
	}{
		{name: "one missed heartbeat", age: 45 * time.Second, want: "warning"},
		{name: "three missed heartbeats", age: 2 * time.Minute, want: "failed"},
		{name: "recent heartbeat recovers", age: 5 * time.Second, want: "online"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := Timestamp{Time: time.Now().UTC().Add(-tc.age)}
			if err := store.db.Model(&Node{}).Where("id = ?", node.ID).Update("last_seen_at", seen).Error; err != nil {
				t.Fatalf("set last seen: %v", err)
			}
			got, err := store.GetNode(ctx, node.ID)
			if err != nil {
				t.Fatalf("get node: %v", err)
			}
			if got.Status != tc.want {
				t.Fatalf("status = %q, want %q", got.Status, tc.want)
			}
		})
	}
}

func TestSaveNodeUpdatesExistingNode(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	node := testNode()
	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("save node: %v", err)
	}

	node.Name = "重命名节点"
	node.Metrics.CPUCount = 16
	node.Metrics.CPUModel = "AMD Ryzen 5 7430U with Radeon Graphics"
	node.Metrics.CPUMHz = 4390.414
	node.Metrics.LoadAverage = []float64{1, 2, 3}
	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("update node: %v", err)
	}

	nodes, err := store.ListNodes(ctx)
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("list returned %d nodes, want 1", len(nodes))
	}
	if nodes[0].Name != "重命名节点" || nodes[0].Metrics.CPUCount != 16 || nodes[0].Metrics.CPUModel != "AMD Ryzen 5 7430U with Radeon Graphics" || nodes[0].Metrics.CPUMHz != 4390.414 {
		t.Fatalf("updated node = %#v", nodes[0])
	}
}

func TestDeleteNodeRemovesNodeAndMetrics(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()
	node.ID = "agent_alma10-01"
	node.ConnectionType = "agent"
	if err := store.SaveAgentNode(ctx, node); err != nil {
		t.Fatalf("save agent node: %v", err)
	}

	if err := store.DeleteNode(ctx, node.ID); err != nil {
		t.Fatalf("delete node: %v", err)
	}
	if _, err := store.GetNode(ctx, node.ID); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("get deleted node error = %v, want ErrNodeNotFound", err)
	}
	var metrics int64
	if err := store.db.Model(&NodeMetric{}).Where("node_id = ?", node.ID).Count(&metrics).Error; err != nil {
		t.Fatalf("count remaining metrics: %v", err)
	}
	if metrics != 0 {
		t.Fatalf("remaining metrics = %d, want 0", metrics)
	}
}

func TestSaveNodePersistsNginxStateAndInstallMethods(t *testing.T) {
	store, _ := openTestStore(t)
	node := testNode()
	node.Nginx = types.Nginx{
		Installed:      true,
		Running:        true,
		Enabled:        true,
		Version:        "1.26.2",
		LogDir:         "/var/log/nginx",
		InstallMethods: []string{types.NginxInstallMethodPackageManager},
	}
	if err := store.SaveNode(context.Background(), node); err != nil {
		t.Fatalf("save node: %v", err)
	}

	got, err := store.GetNode(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if !reflect.DeepEqual(got.Nginx, node.Nginx) {
		t.Fatalf("Nginx = %#v, want %#v", got.Nginx, node.Nginx)
	}

	// 再次保存走冲突更新路径（心跳），日志目录应被覆盖。
	node.Nginx.LogDir = "/srv/nginx/logs"
	if err := store.SaveNode(context.Background(), node); err != nil {
		t.Fatalf("save node again: %v", err)
	}
	got, err = store.GetNode(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if !reflect.DeepEqual(got.Nginx, node.Nginx) {
		t.Fatalf("Nginx after update = %#v, want %#v", got.Nginx, node.Nginx)
	}
}

func testWebsite() types.Website {
	return types.Website{
		ID:         "site_test01",
		NodeID:     "local",
		Domain:     "example.test",
		TargetType: types.WebsiteTargetURL,
		Target:     "http://127.0.0.1:3000",
		ProxyHost:  "$host",
		Rewrites:   []types.WebsiteRewrite{{From: "/old", To: "/new"}},
		Note:       "测试站点",
		Enabled:    true,
		State:      types.WebsiteStateApplied,
	}
}

func TestWebsiteCreateAndUpdateRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}

	website.Enabled = false
	website.State = types.WebsiteStateDisabled
	website.Target = "http://127.0.0.1:4000"
	website.Rewrites = []types.WebsiteRewrite{}
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}

	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.Enabled {
		t.Errorf("updated website enabled = true, want false")
	}
	if got.Target != website.Target {
		t.Errorf("updated target = %q, want %q", got.Target, website.Target)
	}
	if got.State != types.WebsiteStateDisabled {
		t.Errorf("updated state = %q, want %q", got.State, types.WebsiteStateDisabled)
	}
	if got.Rewrites == nil || len(got.Rewrites) != 0 {
		t.Errorf("updated rewrites = %#v, want an empty slice", got.Rewrites)
	}

	websites, err := store.ListWebsites(ctx, website.NodeID)
	if err != nil {
		t.Fatalf("list websites: %v", err)
	}
	if len(websites) != 1 || !reflect.DeepEqual(websites[0], got) {
		t.Fatalf("list websites = %#v, want %#v", websites, got)
	}
}

// TestWebsiteLogFieldsRoundTrip 验证记录日志开关和日志文件路径随网站持久化，更新时可清空。
func TestWebsiteLogFieldsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	website := testWebsite()
	website.LogEnabled = true
	website.LogPath = "/var/log/nginx/example.test.log"
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if !got.LogEnabled || got.LogPath != website.LogPath {
		t.Fatalf("stored log fields = %v %q, want true %q", got.LogEnabled, got.LogPath, website.LogPath)
	}

	website.LogEnabled = false
	website.LogPath = ""
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.LogEnabled || got.LogPath != "" {
		t.Fatalf("updated log fields = %v %q, want false and empty", got.LogEnabled, got.LogPath)
	}
}

func TestUpdateWebsiteReturnsNotFound(t *testing.T) {
	store, _ := openTestStore(t)
	website := testWebsite()
	website.ID = "missing"
	if err := store.UpdateWebsite(context.Background(), website); !errors.Is(err, ErrWebsiteNotFound) {
		t.Fatalf("error = %v, want ErrWebsiteNotFound", err)
	}
}

func TestNodesPersistAcrossReopen(t *testing.T) {
	ctx := context.Background()
	store, path := openTestStore(t)
	want := testNode()
	if err := store.SaveNode(ctx, want); err != nil {
		t.Fatalf("save node: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()

	got, err := reopened.GetNode(ctx, want.ID)
	if err != nil {
		t.Fatalf("get node after reopen: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("persisted node:\n got = %#v\nwant = %#v", got, want)
	}
}

func TestGetNodeReturnsNotFound(t *testing.T) {
	store, _ := openTestStore(t)

	_, err := store.GetNode(context.Background(), "missing")
	if !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("error = %v, want ErrNodeNotFound", err)
	}
}

func TestOpenMigratesLegacySchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	// 旧版本使用手写 SQL 建表，时间列是 TEXT；Open 必须能直接接管该数据库。
	legacy, err := gorm.Open(sqlite.Open(path), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("create legacy database: %v", err)
	}
	if err := legacy.Exec(`
		CREATE TABLE nodes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			hostname TEXT NOT NULL,
			connection_type TEXT NOT NULL,
			status TEXT NOT NULL,
			os TEXT NOT NULL,
			arch TEXT NOT NULL,
			capabilities TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := legacy.Exec(`
		INSERT INTO nodes (id, name, hostname, connection_type, status, os, arch, capabilities, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "local", "旧节点", "legacy-host", "local", "online", "Linux", "amd64",
		`["metrics"]`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z").Error; err != nil {
		t.Fatalf("seed legacy node: %v", err)
	}
	legacyDB, err := legacy.DB()
	if err != nil {
		t.Fatalf("get legacy database handle: %v", err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer store.Close()

	got, err := store.GetNode(ctx, "local")
	if err != nil {
		t.Fatalf("get legacy node: %v", err)
	}
	if got.Name != "旧节点" || !reflect.DeepEqual(got.Capabilities, []string{"metrics"}) {
		t.Fatalf("legacy node = %#v", got)
	}

	node := testNode()
	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("save node to legacy database: %v", err)
	}

	var createdAt string
	if err := store.db.Raw(`SELECT created_at FROM nodes WHERE id = ?`, "local").Scan(&createdAt).Error; err != nil {
		t.Fatalf("read created_at: %v", err)
	}
	if createdAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("created_at = %q, want the original value to be preserved", createdAt)
	}
}
