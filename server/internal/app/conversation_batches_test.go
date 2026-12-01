package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"cfw-policy-llm-agent/server/internal/agentquery"
	"cfw-policy-llm-agent/server/internal/report"
	"cfw-policy-llm-agent/server/internal/storage"

	"cfw-policy-llm-agent/server/internal/workload"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func batchDialogProfile(t *testing.T) workload.Config {
	t.Helper()
	limits := workload.Default("audit")
	limits.AssetsPerBatch = 2
	cfg, err := workload.NewConfig(limits, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDialogueBatchAcceptanceProcessesWholeSetWithDistinctSegmentEvidence(t *testing.T) {
	s, c, _ := selectedGroupDialog(t, 5)
	s.Plans.Workloads = batchDialogProfile(t)
	need := goalTurn(t, s, c.ID, "needs-batch", "检查这些对象的入向，只运行规则")
	if need.Intent.Status != "needs_batch" || len(need.Intent.Selection) != 5 || need.Proposal.PlanID != "" {
		t.Fatal("batch bound silently truncated or executed", need.Intent)
	}
	offered := goalTurn(t, s, c.ID, "offer-batch", "按完整对象集分批审计")
	if offered.Proposal == nil || offered.Proposal.PlanID == "" {
		t.Fatal("no executable batch preview", offered.Intent)
	}
	p, e := s.Store.GetPlan(context.Background(), offered.Proposal.PlanID)
	if e != nil || p.Batch == nil || len(p.Batch.Resources) != 5 || p.Batch.Size != 2 {
		t.Fatal("preview lost full set", p.Batch, e)
	}
	accept, e := s.Store.AcceptIntentProposal(context.Background(), c.ID, offered.Proposal.ID, "accept-batch", s.Plans.ConfigRevision, offered.Intent.Revision)
	if e != nil {
		t.Fatal(e)
	}
	parent, found, e := s.Store.Claim(context.Background())
	if e != nil || !found || parent.ID != accept.Job.ID {
		t.Fatal(e)
	}
	if e = NewWorkflow(s.Store).Run(context.Background(), parent); e != nil {
		t.Fatal("batch workflow failed", e)
	}
	result, e := s.Store.ReadJobWorkspace(context.Background(), parent.ID)
	if e != nil || result.Job.Status != "completed" || result.Job.ResultRef != "" || result.Audit != nil || result.Batch == nil || len(result.Batch.Covered) != 5 || len(result.Batch.Segments) != 3 || len(result.Batch.Unprocessed) != 0 {
		t.Fatal("parent invented merged input/result or lost coverage", e, result.Job, result.Batch)
	}
	manifests := 0
	for _, seg := range result.Batch.Segments {
		if seg.Status != "completed" || seg.Manifest == nil || seg.AuditRef == "" || seg.ReportRef == "" {
			t.Fatal("segment missing actual proof", seg)
		}
		child, e := s.Store.Get(context.Background(), seg.ChildJobID)
		if e != nil || child.ParentJobID != parent.ID || child.Status != "completed" {
			t.Fatal("internal segment became extra queued work", e)
		}
		manifests++
	}
	if manifests != 3 {
		t.Fatal("missing distinct segment manifests")
	}
	jobs, e := s.Store.ListJobs(context.Background(), c.ID, 0, 100)
	if e != nil || len(jobs) != 1 || jobs[0].ID != parent.ID {
		t.Fatal("internal segments occupied public task slots", e)
	}
	usage, e := s.Store.AttemptUsage(context.Background(), "", parent.ID)
	if e != nil || usage.CloudAttempts != 0 || usage.ModelAttempts != 0 {
		t.Fatal("pinned batches made provider requests", e)
	}
}

func TestDialogueBatchSavesRuleReportsAfterAgentRoundsRunOut(t *testing.T) {
	ctx := context.Background()
	s, c, _ := selectedGroupDialog(t, 3)
	limits := workload.Default("audit")
	limits.AssetsPerBatch, limits.MaxRounds = 2, 2
	var err error
	s.Plans.Workloads, err = workload.NewConfig(limits, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Plans.ModelReady = true
	offered := goalTurn(t, s, c.ID, "offer-model-batch", "检查这些对象的入向，按完整对象集分批审计，使用模型")
	if offered.Proposal == nil || offered.Proposal.PlanID == "" || !offered.Proposal.Effects.AllowModelRequests {
		t.Fatal("expected a batch plan with model effects", offered.Proposal)
	}
	accepted, err := s.Store.AcceptIntentProposal(ctx, c.ID, offered.Proposal.ID, "accept-model-batch", s.Plans.ConfigRevision, offered.Intent.Revision)
	if err != nil {
		t.Fatal(err)
	}
	parent, found, err := s.Store.Claim(ctx)
	if err != nil || !found || parent.ID != accepted.Job.ID {
		t.Fatal("could not claim accepted batch", err)
	}
	workflow := NewWorkflow(s.Store)
	factory := AgentModelFactoryFunc(func(ctx context.Context, jobID string) (model.BaseChatModel, error) {
		fixture, err := appAgentFactory(false).NewModel(ctx, jobID)
		if err != nil {
			return nil, err
		}
		return &appFixtureModel{generate: func(ctx context.Context, messages []*schema.Message) (*schema.Message, error) {
			reply, err := fixture.Generate(ctx, messages)
			if err != nil || len(reply.ToolCalls) != 0 {
				return reply, err
			}
			var output agentquery.Output
			if err = json.Unmarshal([]byte(reply.Content), &output); err != nil {
				return nil, err
			}
			output.Recommendations = []agentquery.Recommendation{}
			content, err := json.Marshal(output)
			if err != nil {
				return nil, err
			}
			reply.Content = string(content)
			return reply, nil
		}}, nil
	})
	workflow.Agent = NewAgentService(s.Store, factory, s.Plans.ConfigRevision, nil)
	var partial JobFailure
	if err = workflow.Run(ctx, parent); !errors.As(err, &partial) || !partial.Partial {
		t.Fatal("expected a partial model stage with completed rule coverage", err)
	}
	batch, err := s.Store.GetBatchRequest(ctx, parent.ID)
	if err != nil || batch.Status != "partial" || len(batch.Segments) != 2 || len(batch.Covered) != 3 || len(batch.Unprocessed) != 0 || batch.Usage.ModelCalls != 2 {
		t.Fatal("batch lost coverage or spent additional model rounds", batch, err)
	}
	first, second := batch.Segments[0], batch.Segments[1]
	if first.Status != "completed" || second.Status != "partial" || second.ErrorCode != storage.BatchModelRoundsExhausted || second.Manifest == nil || second.AuditRef == "" || second.ReportRef == "" {
		t.Fatal("remaining segment did not persist its rule report", first.Status, second)
	}
	stored, err := s.Store.GetReport(ctx, second.ReportRef)
	var doc report.Document
	if err != nil || json.Unmarshal(stored.Content, &doc) != nil || doc.Execution == nil || doc.Execution.ModelStage != "model_skipped_round_limit" || doc.Agent != nil {
		t.Fatal("saved report lost the skip reason", err, doc.Execution)
	}
	markdown, err := NewAuditService(s.Store).Report(ctx, second.AuditRef, "markdown", "batch-markdown")
	if err != nil || !strings.Contains(string(markdown.Content), "任务的 Agent 轮数已用完") {
		t.Fatal("report export lost the skip reason", err)
	}
}
