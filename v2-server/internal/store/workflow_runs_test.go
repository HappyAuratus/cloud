package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/wanglongan587/cloud/v2-server/internal/execution"
	"github.com/wanglongan587/cloud/v2-server/internal/store"
	"github.com/wanglongan587/cloud/v2-server/internal/store/storetest"
)

func workflowProject(t *testing.T, s *store.Store, user, tenant, id string) store.Project {
	t.Helper()
	project, err := s.CreateProject(context.Background(), execution.Scope{TenantID: tenant, UserID: user}, store.Project{
		ID:            id,
		Name:          "演示项目",
		RepositoryURL: "https://example.invalid/demo.git",
		Branch:        "main",
		Commit:        "0123456789abcdef0123456789abcdef01234567",
		MirrorPath:    "/tmp/" + id,
		SnapshotRef:   "refs/ora/snapshots/" + id,
	})
	if err != nil {
		t.Fatal(err)
	}
	return project
}

func publishedWorkflow(t *testing.T, s *store.Store, tenant, name, version string) (store.Workflow, store.WorkflowSnapshot) {
	t.Helper()
	ctx := context.Background()
	w, _, err := s.CreateWorkflow(ctx, tenant, name, graphA)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.PublishWorkflow(ctx, tenant, w.ID, version, nil)
	if err != nil {
		t.Fatal(err)
	}
	return w, snapshot
}

func TestWorkflowRunFreezesPublishedVersion(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "run-owner")
	ctx := context.Background()
	project := workflowProject(t, s, user, tenant, "project-1")
	w, published := publishedWorkflow(t, s, tenant, "运行工作流", "v1")

	input := "检查这次改动"
	run, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{
		ProjectID: project.ID,
		Input:     &input,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.WorkflowStatusPending || run.SnapshotID != published.ID {
		t.Fatalf("run = %+v", run)
	}
	if run.Name != "运行工作流" || run.ProjectID != project.ID || run.Input == nil || *run.Input != input {
		t.Fatalf("frozen run fields = %+v", run)
	}
	if string(run.State) != `{"current_nodes": []}` {
		t.Fatalf("initial state = %s", run.State)
	}
	root, err := s.WorkflowRunRootScope(ctx, tenant, run.ID)
	if err != nil || root != "root:"+run.ID {
		t.Fatalf("root scope = %q %v", root, err)
	}

	// The definition owner controls which published version a run freezes; the draft never runs.
	other, _, err := s.CreateWorkflow(ctx, tenant, "未发布", graphA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkflowRun(ctx, tenant, other.ID, "", store.WorkflowRunInput{ProjectID: project.ID}); !errors.Is(err, store.ErrWorkflowNoPublishedSnapshot) {
		t.Fatalf("unpublished workflow = %v", err)
	}
	ownDraft, err := s.WorkflowDraft(ctx, tenant, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkflowRun(ctx, tenant, w.ID, ownDraft.ID, store.WorkflowRunInput{ProjectID: project.ID}); !errors.Is(err, store.ErrWorkflowDraftSnapshot) {
		t.Fatalf("draft snapshot = %v", err)
	}
	if _, err := s.CreateWorkflowRun(ctx, tenant, w.ID, other.ID, store.WorkflowRunInput{ProjectID: project.ID}); !errors.Is(err, store.ErrWorkflowSnapshotNotFound) {
		t.Fatalf("foreign snapshot = %v", err)
	}
	if _, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{ProjectID: "missing"}); !errors.Is(err, store.ErrProjectNotFound) {
		t.Fatalf("unknown project = %v", err)
	}
	if _, err := s.CreateWorkflowRun(ctx, tenant, "00000000-0000-0000-0000-000000000000", "", store.WorkflowRunInput{ProjectID: project.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown workflow = %v", err)
	}

	// An explicit published snapshot older than the current pointer stays runnable.
	if _, err := s.PublishWorkflow(ctx, tenant, w.ID, "v2", nil); err != nil {
		t.Fatal(err)
	}
	older, err := s.CreateWorkflowRun(ctx, tenant, w.ID, published.ID, store.WorkflowRunInput{
		ProjectID:   project.ID,
		Name:        "  指定旧版本  ",
		TriggerKind: "schedule",
		TriggerRef:  "schedule:config-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if older.SnapshotID != published.ID || older.Name != "  指定旧版本  " {
		t.Fatalf("explicit snapshot run = %+v", older)
	}
}

func TestWorkflowArchiveKeepsRunReferences(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "reference-owner")
	ctx := context.Background()
	project := workflowProject(t, s, user, tenant, "project-3")
	w, v1 := publishedWorkflow(t, s, tenant, "引用保护", "v1")
	run, err := s.CreateWorkflowRun(ctx, tenant, w.ID, v1.ID, store.WorkflowRunInput{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishWorkflow(ctx, tenant, w.ID, "v2", nil); err != nil {
		t.Fatal(err)
	}
	frozen, err := s.WorkflowRunSnapshot(ctx, tenant, run.ID)
	if err != nil || frozen.ID != v1.ID || frozen.Version != "v1" {
		t.Fatalf("frozen snapshot = %+v %v", frozen, err)
	}
	if _, err := s.WorkflowRunSnapshot(ctx, tenant, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("snapshot of unknown run = %v", err)
	}
	// v1 is no longer active but a live run froze it, so history must keep resolving.
	if _, err := s.DeleteWorkflowSnapshot(ctx, tenant, w.ID, "v1"); !errors.Is(err, store.ErrWorkflowSnapshotInUse) {
		t.Fatalf("delete referenced version = %v", err)
	}
	if err := s.DeleteWorkflow(ctx, tenant, w.ID); err != nil {
		t.Fatalf("archive referenced workflow: %v", err)
	}
	if _, err := s.Workflow(ctx, tenant, w.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("archived definition is still readable: %v", err)
	}
	// Definition-scoped snapshot reads hide with the archived definition; the run's frozen graph
	// below stays readable because it reads through the run scope instead.
	for name, read := range map[string]func() error{
		"draft":    func() error { _, err := s.WorkflowDraft(ctx, tenant, w.ID); return err },
		"snapshot": func() error { _, err := s.WorkflowSnapshot(ctx, tenant, w.ID, v1.ID); return err },
		"graph":    func() error { _, err := s.WorkflowSnapshotGraph(ctx, tenant, w.ID, v1.ID); return err },
	} {
		if err := read(); !errors.Is(err, store.ErrWorkflowSnapshotNotFound) {
			t.Fatalf("archived definition %s read = %v, want ErrWorkflowSnapshotNotFound", name, err)
		}
	}
	if history, err := s.WorkflowRuns(ctx, tenant, w.ID, ""); err != nil || len(history) != 0 {
		t.Fatalf("archived definition history = %+v %v, want an empty list", history, err)
	}
	for name, runs := range map[string][]store.WorkflowRunSummary{
		"project": mustWorkflowRuns(t, s, tenant, "", project.ID),
		"tenant":  mustWorkflowRuns(t, s, tenant, "", ""),
	} {
		for _, row := range runs {
			if row.ID == run.ID {
				t.Fatalf("%s run list still includes archived definition run %+v", name, row)
			}
		}
	}
	kept, err := s.WorkflowRun(ctx, tenant, run.ID)
	if err != nil || kept.ID != run.ID || kept.SnapshotID != v1.ID || kept.Status != store.WorkflowStatusPending {
		t.Fatalf("run after archive = %+v %v", kept, err)
	}
	archivedSnapshot, err := s.WorkflowRunSnapshot(ctx, tenant, run.ID)
	if err != nil || archivedSnapshot.ID != v1.ID || archivedSnapshot.Graph != v1.Graph {
		t.Fatalf("frozen graph after archive = %+v %v", archivedSnapshot, err)
	}
	const foreignTenant = "00000000-0000-0000-0000-000000000000"
	if _, err := s.WorkflowRun(ctx, foreignTenant, run.ID); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("foreign tenant reads archived run: %v", err)
	}
	if _, err := s.WorkflowRunSnapshot(ctx, foreignTenant, run.ID); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("foreign tenant reads archived graph: %v", err)
	}
	// A started run is still working; deleting it would abandon its live node.
	if _, err := s.StartWorkflowRun(ctx, tenant, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkflowRun(ctx, tenant, run.ID); !errors.Is(err, store.ErrWorkflowRunActive) {
		t.Fatalf("delete running run = %v", err)
	}
	if err := s.DeleteWorkflowRun(ctx, tenant, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("delete unknown run = %v", err)
	}

	// Explicit run deletion remains separate from archiving its definition.
	if _, err := s.FinishWorkflowRun(ctx, tenant, run.ID, store.WorkflowStatusSucceeded, nil, nil); err != nil {
		t.Fatalf("finish run before explicit deletion: %v", err)
	}
	if err := s.DeleteWorkflowRun(ctx, tenant, run.ID); err != nil {
		t.Fatalf("delete finished run: %v", err)
	}
	if _, err := s.WorkflowRun(ctx, tenant, run.ID); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("deleted run is still readable: %v", err)
	}
	if _, err := s.WorkflowRunSnapshot(ctx, tenant, run.ID); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("deleted run graph is still readable: %v", err)
	}
}

func mustWorkflowRuns(t *testing.T, s *store.Store, tenant, workflowID, projectID string) []store.WorkflowRunSummary {
	t.Helper()
	runs, err := s.WorkflowRuns(context.Background(), tenant, workflowID, projectID)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestWorkflowRunReadsNodesAndScopes(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "history-owner")
	ctx := context.Background()
	project := workflowProject(t, s, user, tenant, "project-2")
	w, published := publishedWorkflow(t, s, tenant, "历史工作流", "v1")

	first, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}

	runs, err := s.WorkflowRuns(ctx, tenant, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].ID != first.ID || runs[1].ID != second.ID {
		t.Fatalf("run list order = %+v", runs)
	}
	if runs[0].Version != "v1" || runs[0].ProjectID != project.ID || runs[0].Status != store.WorkflowStatusPending || runs[0].StartedBy != "" || runs[0].StartedByName != "" {
		t.Fatalf("summary = %+v", runs[0])
	}
	if byProject, err := s.WorkflowRuns(ctx, tenant, "", project.ID); err != nil || len(byProject) != 2 {
		t.Fatalf("project filter = %+v %v", byProject, err)
	}
	if none, err := s.WorkflowRuns(ctx, tenant, w.ID, "other-project"); err != nil || len(none) != 0 {
		t.Fatalf("unknown project filter = %+v %v", none, err)
	}

	if err := s.SetWorkflowStarter(ctx, tenant, first.ID, user); err != nil {
		t.Fatal(err)
	}
	started, err := s.StartWorkflowRun(ctx, tenant, first.ID)
	if err != nil || started.Status != store.WorkflowStatusRunning || started.StartedAt == nil || started.StartedBy != user || started.StartedByName != "history-owner" {
		t.Fatalf("start = %+v %v", started, err)
	}
	listedAfterStart, err := s.WorkflowRuns(ctx, tenant, w.ID, "")
	if err != nil || listedAfterStart[0].StartedBy != user || listedAfterStart[0].StartedByName != "history-owner" {
		t.Fatalf("summary after start = %+v %v", listedAfterStart, err)
	}
	engineCtx, err := s.WorkflowEngineContext(ctx, first.ID)
	if err != nil || engineCtx.Run.StartedBy != user {
		t.Fatalf("engine context starter = %+v %v", engineCtx.Run, err)
	}
	if _, err := s.StartWorkflowRun(ctx, tenant, first.ID); !errors.Is(err, store.ErrWorkflowRunState) {
		t.Fatalf("double start = %v", err)
	}
	if _, err := s.StartWorkflowRun(ctx, tenant, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("start unknown run = %v", err)
	}

	node, err := s.CreateWorkflowNodeRun(ctx, tenant, first.ID, store.WorkflowNodeRunInput{
		NodeID: "agent-1", NodeType: "agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if node.Status != store.WorkflowStatusRunning || node.ScopeID != "root:"+first.ID || node.StartedAt == nil || node.Iteration != nil {
		t.Fatalf("node = %+v", node)
	}
	if _, err := s.CreateWorkflowNodeRun(ctx, tenant, first.ID, store.WorkflowNodeRunInput{NodeID: "agent-1", NodeType: "agent"}); !errors.Is(err, store.ErrWorkflowNodeRunExists) {
		t.Fatalf("duplicate live attempt = %v", err)
	}
	iteration := 2
	round, err := s.CreateWorkflowNodeRun(ctx, tenant, first.ID, store.WorkflowNodeRunInput{
		NodeID: "agent-1", NodeType: "agent", Iteration: &iteration,
	})
	if err != nil {
		t.Fatalf("iteration round = %v", err)
	}
	if round.Iteration == nil || *round.Iteration != 2 {
		t.Fatalf("iteration row = %+v", round)
	}

	nodes, err := s.WorkflowRunNodes(ctx, tenant, first.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("nodes = %+v %v", nodes, err)
	}

	// Parking is the only way into `awaitingInput`; the stored status stays `running`.
	parked, err := s.ParkWorkflowNodeRun(ctx, tenant, first.ID, node.ID)
	if err != nil || parked.Status != store.WorkflowStatusPending {
		t.Fatalf("park = %+v %v", parked, err)
	}
	if _, err := s.ParkWorkflowNodeRun(ctx, tenant, first.ID, node.ID); !errors.Is(err, store.ErrWorkflowNodeRunState) {
		t.Fatalf("double park = %v", err)
	}
	if _, err := s.ParkWorkflowNodeRun(ctx, tenant, first.ID, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, store.ErrWorkflowNodeRunNotFound) {
		t.Fatalf("park missing node = %v", err)
	}
	detail, err := s.WorkflowRun(ctx, tenant, first.ID)
	if err != nil || detail.Status != "awaitingInput" || detail.StartedBy != user || detail.StartedByName != "history-owner" {
		t.Fatalf("derived run status = %+v %v", detail, err)
	}
	// A pending node in a different run does not make this one await input.
	otherRun, err := s.WorkflowRun(ctx, tenant, second.ID)
	if err != nil || otherRun.Status != store.WorkflowStatusPending {
		t.Fatalf("unrelated run status = %+v %v", otherRun, err)
	}

	scopes, err := s.WorkflowRunScopes(ctx, tenant, first.ID)
	if err != nil || len(scopes) != 0 {
		t.Fatalf("root scope must not be listed = %+v %v", scopes, err)
	}

	unknown := "00000000-0000-0000-0000-000000000000"
	if _, err := s.WorkflowRun(ctx, unknown, first.ID); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("cross-tenant run read = %v", err)
	}
	if _, err := s.CreateWorkflowNodeRun(ctx, tenant, unknown, store.WorkflowNodeRunInput{NodeID: "x", NodeType: "agent"}); !errors.Is(err, store.ErrWorkflowRunNotFound) {
		t.Fatalf("node on unknown run = %v", err)
	}
	if nodes, err := s.WorkflowRunNodes(ctx, unknown, first.ID); err != nil || len(nodes) != 0 {
		t.Fatalf("cross-tenant nodes = %+v %v", nodes, err)
	}
	if run, err := s.WorkflowRun(ctx, tenant, first.ID); err != nil || run.SnapshotID != published.ID {
		t.Fatalf("run snapshot = %+v %v", run, err)
	}
}

func TestWorkflowNodeDispatchCreatesOneLiveAttempt(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "dispatch-owner")
	ctx := context.Background()
	project := workflowProject(t, s, user, tenant, "project-dispatch")
	w, _ := publishedWorkflow(t, s, tenant, "派发", "v1")
	run, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartWorkflowRun(ctx, tenant, run.ID); err != nil {
		t.Fatal(err)
	}

	const dispatchers = 8
	errs := make([]error, dispatchers)
	var wg sync.WaitGroup
	for i := range dispatchers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.CreateWorkflowNodeRun(ctx, tenant, run.ID, store.WorkflowNodeRunInput{
				NodeID: "agent-1", NodeType: "agent",
			})
		}(i)
	}
	wg.Wait()
	created := 0
	for _, err := range errs {
		switch {
		case err == nil:
			created++
		case errors.Is(err, store.ErrWorkflowNodeRunExists):
		default:
			t.Fatalf("unexpected dispatch error: %v", err)
		}
	}
	if created != 1 {
		t.Fatalf("%d concurrent dispatches created the attempt", created)
	}
	nodes, err := s.WorkflowRunNodes(ctx, tenant, run.ID)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("live attempts = %+v %v", nodes, err)
	}
}

// TestWorkflowRunCreationAndDeletionSerialize proves the definition row lock orders admission
// before archive: either creation wins and its run remains readable, or archive wins and creation
// finds no definition. Both may succeed, but archive must not hide an admitted run.
func TestWorkflowRunCreationAndDeletionSerialize(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "serialize-owner")
	project := workflowProject(t, s, user, tenant, "project-serialize")
	for i := range 6 {
		ctx := context.Background()
		w, _ := publishedWorkflow(t, s, tenant, "串行"+string(rune('a'+i)), "v1")
		var createErr, deleteErr error
		var created store.WorkflowRun
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			created, createErr = s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{ProjectID: project.ID})
		}()
		go func() {
			defer wg.Done()
			deleteErr = s.DeleteWorkflow(ctx, tenant, w.ID)
		}()
		wg.Wait()

		switch {
		case createErr == nil && deleteErr == nil:
			// Both transactions finishing does not show which one went first: a run admitted before
			// the archive stays readable by ID. Post-archive admission is refused by
			// createWorkflowRun's FOR UPDATE … deleted_at IS NULL lock, covered by the HTTP test's
			// "creating a run after archive returns 404" case.
			if _, err := s.WorkflowRun(ctx, tenant, created.ID); err != nil {
				t.Fatalf("round %d: archive hid an admitted run: %v", i, err)
			}
		case errors.Is(createErr, store.ErrNotFound) && deleteErr == nil:
		default:
			t.Fatalf("round %d: create=%v delete=%v", i, createErr, deleteErr)
		}
	}
}

// TestWorkflowNodeDispatchAndRunDeletionSerialize covers the race between a dispatch and deleting
// the run: the run row lock makes it impossible to leave a live node on a deleted run.
func TestWorkflowNodeDispatchAndRunDeletionSerialize(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "dispatch-delete-owner")
	project := workflowProject(t, s, user, tenant, "project-dispatch-delete")
	w, _ := publishedWorkflow(t, s, tenant, "派发删除", "v1")
	for i := range 6 {
		ctx := context.Background()
		run, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", store.WorkflowRunInput{ProjectID: project.ID})
		if err != nil {
			t.Fatal(err)
		}
		var createErr, deleteErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, createErr = s.CreateWorkflowNodeRun(ctx, tenant, run.ID, store.WorkflowNodeRunInput{
				NodeID: "agent-1", NodeType: "agent",
			})
		}()
		go func() {
			defer wg.Done()
			deleteErr = s.DeleteWorkflowRun(ctx, tenant, run.ID)
		}()
		wg.Wait()
		switch {
		case createErr == nil && errors.Is(deleteErr, store.ErrWorkflowRunActive):
		case errors.Is(createErr, store.ErrWorkflowRunNotFound) && deleteErr == nil:
		default:
			t.Fatalf("round %d: dispatch=%v delete=%v", i, createErr, deleteErr)
		}
	}
}

// TestWorkflowRunCreationAndVersionDeletionSerialize covers a run freezing a version while that
// version is deleted: either the run wins and deletion is refused as in-use, or deletion wins and
// the run cannot find the snapshot. A run never freezes a deleted version.
func TestWorkflowRunCreationAndVersionDeletionSerialize(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "freeze-delete-owner")
	project := workflowProject(t, s, user, tenant, "project-freeze-delete")
	for i := range 6 {
		ctx := context.Background()
		w, v1 := publishedWorkflow(t, s, tenant, "冻结"+string(rune('a'+i)), "v1")
		if _, err := s.PublishWorkflow(ctx, tenant, w.ID, "v2", nil); err != nil {
			t.Fatal(err)
		}
		var createErr, deleteErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, createErr = s.CreateWorkflowRun(ctx, tenant, w.ID, v1.ID, store.WorkflowRunInput{ProjectID: project.ID})
		}()
		go func() {
			defer wg.Done()
			_, deleteErr = s.DeleteWorkflowSnapshot(ctx, tenant, w.ID, "v1")
		}()
		wg.Wait()
		switch {
		case createErr == nil && errors.Is(deleteErr, store.ErrWorkflowSnapshotInUse):
		case errors.Is(createErr, store.ErrWorkflowSnapshotNotFound) && deleteErr == nil:
		default:
			t.Fatalf("round %d: create=%v delete=%v", i, createErr, deleteErr)
		}
	}
}

func TestWorkflowRunStarterPersistsAcrossFinishCancelAndSchedule(t *testing.T) {
	s := storetest.Open(t)
	user, tenant := storetest.Login(t, s, "starter-lifecycle-owner")
	ctx := context.Background()
	project := workflowProject(t, s, user, tenant, "project-starter-lifecycle")
	w, _ := publishedWorkflow(t, s, tenant, "发起人追踪", "v1")

	startAs := func(in store.WorkflowRunInput) store.WorkflowRun {
		t.Helper()
		created, err := s.CreateWorkflowRun(ctx, tenant, w.ID, "", in)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetWorkflowStarter(ctx, tenant, created.ID, user); err != nil {
			t.Fatal(err)
		}
		if _, err := s.StartWorkflowRun(ctx, tenant, created.ID); err != nil {
			t.Fatal(err)
		}
		return created
	}

	// 1. Succeeded run keeps starter name in detail and list.
	okRun := startAs(store.WorkflowRunInput{ProjectID: project.ID, Name: "成功运行"})
	out := `{"ok":true}`
	finished, err := s.FinishWorkflowRun(ctx, tenant, okRun.ID, store.WorkflowStatusSucceeded, &out, nil)
	if err != nil || finished.Status != store.WorkflowStatusSucceeded || finished.StartedBy != user || finished.StartedByName != "starter-lifecycle-owner" {
		t.Fatalf("finish succeeded = %+v %v", finished, err)
	}

	// 2. Failed run keeps starter name.
	failRun := startAs(store.WorkflowRunInput{ProjectID: project.ID, Name: "失败运行"})
	errMsg := "node failed"
	failed, err := s.FinishWorkflowRun(ctx, tenant, failRun.ID, store.WorkflowStatusFailed, nil, &errMsg)
	if err != nil || failed.Status != store.WorkflowStatusFailed || failed.StartedBy != user || failed.StartedByName != "starter-lifecycle-owner" {
		t.Fatalf("finish failed = %+v %v", failed, err)
	}

	// 3. Cancelled run keeps starter name.
	cancelRun := startAs(store.WorkflowRunInput{ProjectID: project.ID, Name: "取消运行"})
	cancelled, err := s.CancelWorkflowRun(ctx, tenant, cancelRun.ID)
	if err != nil || cancelled.Status != store.WorkflowStatusCancelled || cancelled.StartedBy != user || cancelled.StartedByName != "starter-lifecycle-owner" {
		t.Fatalf("cancel = %+v %v", cancelled, err)
	}

	// 4. Scheduled workflow run keeps starter name across ScheduledWorkflowRun, detail and lists.
	schedRun := startAs(store.WorkflowRunInput{
		ProjectID:   project.ID,
		Name:        "定时运行",
		TriggerKind: "schedule",
		TriggerRef:  "occ-starter-1",
	})
	foundSched, err := s.ScheduledWorkflowRun(ctx, tenant, "occ-starter-1")
	if err != nil || foundSched.ID != schedRun.ID || foundSched.StartedBy != user || foundSched.StartedByName != "starter-lifecycle-owner" {
		t.Fatalf("scheduled run = %+v %v", foundSched, err)
	}

	for _, id := range []string{okRun.ID, failRun.ID, cancelRun.ID, schedRun.ID} {
		got, err := s.WorkflowRun(ctx, tenant, id)
		if err != nil || got.StartedBy != user || got.StartedByName != "starter-lifecycle-owner" {
			t.Fatalf("WorkflowRun(%s) = %+v %v", id, got, err)
		}
	}
	listed, err := s.WorkflowRuns(ctx, tenant, w.ID, project.ID)
	if err != nil || len(listed) != 4 {
		t.Fatalf("WorkflowRuns = %+v %v", listed, err)
	}
	for _, item := range listed {
		if item.StartedBy != user || item.StartedByName != "starter-lifecycle-owner" {
			t.Fatalf("listed run %s starter = (%q, %q), want (%q, starter-lifecycle-owner)", item.ID, item.StartedBy, item.StartedByName, user)
		}
	}
}
