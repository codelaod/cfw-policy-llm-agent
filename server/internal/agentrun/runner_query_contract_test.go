package agentrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"cfw-policy-llm-agent/server/internal/agentquery"
	"cfw-policy-llm-agent/server/internal/audit"
	"cfw-policy-llm-agent/server/internal/domain"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"
)

// This adapter keeps the real query result JSON unchanged. In particular, it
// must not rename evidence_refs just to satisfy the runner's event projection.
type contractQuery struct{ inner *agentquery.Service }

func (q contractQuery) InitialContext() string { return q.inner.InitialContext() }
func (q contractQuery) BeginTurn()             { q.inner.BeginTurn() }
func (q contractQuery) Invoke(ctx context.Context, name, args string) (string, error) {
	value, err := q.inner.Invoke(ctx, name, args)
	if errors.Is(err, agentquery.ErrDenied) {
		return "", Controlled("QUERY_REFERENCE_DENIED")
	}
	return value, err
}
func (q contractQuery) ValidateFinal(text string) (json.RawMessage, error) {
	out, err := q.inner.ValidateFinal(text)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(out)
	return data, err
}
func (q contractQuery) Tools() []*schema.ToolInfo {
	infos := []*schema.ToolInfo{}
	for _, definition := range q.inner.Tools() {
		var params jsonschema.Schema
		if json.Unmarshal(definition.Parameters, &params) != nil {
			panic("invalid server-owned tool schema")
		}
		infos = append(infos, &schema.ToolInfo{Name: definition.Name, Desc: definition.Description, ParamsOneOf: schema.NewParamsOneOfByJSONSchema(&params)})
	}
	return infos
}

func TestSecurityGroupWithManyEvidenceRefsReachesModel(t *testing.T) {
	in, err := audit.SyntheticExample("internet-in")
	if err != nil {
		t.Fatal(err)
	}
	conditions := make(map[string]string)
	for i := range 12 {
		conditions[fmt.Sprintf("ProviderField%d", i)] = `""`
	}
	in.Assets[0].SecurityGroupCollection = "complete"
	in.Assets[0].SecurityGroups = []domain.SecurityGroupEvidence{{
		ID: "sg-test", Region: "cn-beijing", Complete: true, ObservedAt: in.CollectedAt,
		Permissions: make([]domain.SecurityGroupPermission, 4),
	}}
	for i := range in.Assets[0].SecurityGroups[0].Permissions {
		in.Assets[0].SecurityGroups[0].Permissions[i] = domain.SecurityGroupPermission{
			Direction: "ingress", Action: "accept", Protocol: "tcp", Source: "192.0.2.0/24", PortRange: "443/443", Priority: "1", Conditions: conditions,
		}
	}
	queries, err := agentquery.New(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	var initial agentquery.InitialView
	if err := json.Unmarshal([]byte(queries.InitialContext()), &initial); err != nil {
		t.Fatal(err)
	}
	var events []Event
	var fullRefs []string
	step := 0
	configured := Task{Kind: "assistant_turn", Queries: contractQuery{queries}, NewModel: func(context.Context) (model.BaseChatModel, error) {
		return &scriptedModel{generate: func(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
			step++
			if step == 1 {
				args, _ := json.Marshal(map[string]string{"asset_ref": initial.Assets[0]})
				return calls(call("live-shaped-sg", "get_security_group_rules", string(args))), nil
			}
			for _, message := range messages {
				if message.Role == schema.Tool && message.ToolCallID == "live-shaped-sg" {
					var result agentquery.ToolResult
					if err := json.Unmarshal([]byte(message.Content), &result); err != nil {
						return nil, err
					}
					fullRefs = result.EvidenceRefs
				}
			}
			output := agentquery.Output{ScopeRef: initial.ScopeRef, RuleVersion: initial.RuleVersion, SourceKind: initial.SourceKind, AssessmentBasis: initial.AssessmentBasis, Explanation: "请确认实际服务和授权。"}
			return answer(agentquery.MarshalOutput(output)), nil
		}}, nil
	}}
	outcome, err := Run(context.Background(), configured, Config{}, SinkFunc(func(_ context.Context, event Event) error {
		events = append(events, event)
		return nil
	}))
	if err != nil || outcome.ModelCalls != 2 || len(fullRefs) <= 32 {
		t.Fatalf("full result did not reach the model: %d evidence refs, %+v, %v", len(fullRefs), outcome, err)
	}
	if len(events) != 2 || events[1].Status != "succeeded" || !slices.Equal(events[1].EvidenceRefs, fullRefs[:32]) {
		t.Fatalf("tool event did not record a bounded summary: %+v", events)
	}
	if !queries.LocalBindings()[fullRefs[len(fullRefs)-1]].Returned {
		t.Fatal("evidence outside the event summary lost its local binding")
	}
}

func TestRealQueryServiceEvidenceContractReachesFinalOutputAndEvents(t *testing.T) {
	in, err := audit.SyntheticExample("internet-in")
	if err != nil {
		t.Fatal(err)
	}
	queries, err := agentquery.New(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	var initial agentquery.InitialView
	if err = json.Unmarshal([]byte(queries.InitialContext()), &initial); err != nil {
		t.Fatal(err)
	}
	var emitted []Event
	var returnedEvidence []string
	step := 0
	configured := Task{Kind: "assistant_turn", Queries: contractQuery{queries}, NewModel: func(context.Context) (model.BaseChatModel, error) {
		return &scriptedModel{generate: func(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
			step++
			if step == 1 {
				return calls(call("real-query-asset", "get_asset_context", `{"asset_ref":"`+initial.Assets[0]+`"}`)), nil
			}
			for _, message := range messages {
				if message.Role == schema.Tool && message.ToolCallID == "real-query-asset" {
					var result agentquery.ToolResult
					if err := json.Unmarshal([]byte(message.Content), &result); err != nil {
						return nil, err
					}
					returnedEvidence = result.EvidenceRefs
				}
			}
			out := agentquery.Output{ScopeRef: initial.ScopeRef, RuleVersion: initial.RuleVersion, SourceKind: initial.SourceKind, AssessmentBasis: initial.AssessmentBasis, Explanation: "这些是固定资料下的待确认建议。", Recommendations: []agentquery.Recommendation{{Kind: "confirm_information", TargetKind: "asset", TargetRef: initial.Assets[0], BasisKind: "unknown_followup", EvidenceRefs: returnedEvidence, Action: "confirm_intent", Conditions: []string{"需要操作者核对业务资料"}, Impact: "业务要求会影响审计判据", ManualNextStep: "在资产页面预览并确认业务资料"}}}
			return answer(agentquery.MarshalOutput(out)), nil
		}}, nil
	}}
	outcome, err := Run(context.Background(), configured, Config{}, SinkFunc(func(_ context.Context, event Event) error { emitted = append(emitted, event); return nil }))
	if err != nil {
		t.Fatalf("real query result was rejected: %v", err)
	}
	if outcome.ModelCalls != 2 || outcome.ToolCalls != 1 || len(outcome.Output) == 0 || len(returnedEvidence) == 0 {
		t.Fatal("real query result did not reach final domain validation")
	}
	if len(emitted) != 2 || emitted[1].Type != "tool_finished" || emitted[1].Status != "succeeded" || len(emitted[1].EvidenceRefs) != len(returnedEvidence) || emitted[1].EvidenceRefs[0] != returnedEvidence[0] {
		t.Fatal("tool event did not retain actual returned evidence references")
	}
}

func TestDeniedBusinessReferenceReturnsToModelWithoutReadingIt(t *testing.T) {
	in, err := audit.SyntheticExample("internet-in")
	if err != nil {
		t.Fatal(err)
	}
	queries, err := agentquery.New(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	var initial agentquery.InitialView
	if err = json.Unmarshal([]byte(queries.InitialContext()), &initial); err != nil {
		t.Fatal(err)
	}
	finished := make(map[string]Event)
	step := 0
	configured := Task{Kind: "assistant_turn", Queries: contractQuery{queries}, NewModel: func(context.Context) (model.BaseChatModel, error) {
		return &scriptedModel{generate: func(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
			step++
			toolResult := func(id string) string {
				for _, message := range messages {
					if message.Role == schema.Tool && message.ToolCallID == id {
						return message.Content
					}
				}
				return ""
			}
			switch step {
			case 1:
				return calls(call("asset-context", "get_asset_context", `{"asset_ref":"`+initial.Assets[0]+`"}`),
					call("wrong-intent", "get_business_intent", `{"business_ref":"`+initial.IntentRef+`"}`)), nil
			case 2:
				var denied agentquery.ToolResult
				if json.Unmarshal([]byte(toolResult("wrong-intent")), &denied) != nil || denied.Status != "reference_denied" || len(denied.EvidenceRefs) != 0 || denied.Data != nil {
					return nil, errors.New("denied lookup must return an error result without evidence")
				}
				var asset struct {
					Data struct {
						BusinessRef string `json:"business_ref"`
					} `json:"data"`
				}
				if json.Unmarshal([]byte(toolResult("asset-context")), &asset) != nil || asset.Data.BusinessRef == "" {
					return nil, errors.New("valid sibling result must be available on the next turn")
				}
				return calls(call("correct-intent", "get_business_intent", `{"business_ref":"`+asset.Data.BusinessRef+`"}`)), nil
			default:
				var intent agentquery.ToolResult
				if json.Unmarshal([]byte(toolResult("correct-intent")), &intent) != nil || intent.Status != "available" || len(intent.EvidenceRefs) == 0 {
					return nil, errors.New("lookup using an issued reference must succeed")
				}
				return answer(agentquery.MarshalOutput(agentquery.Output{ScopeRef: initial.ScopeRef, RuleVersion: initial.RuleVersion, SourceKind: initial.SourceKind, AssessmentBasis: initial.AssessmentBasis, Explanation: "已查阅固定业务资料。"})), nil
			}
		}}, nil
	}}
	out, err := Run(context.Background(), configured, Config{}, SinkFunc(func(_ context.Context, event Event) error {
		if event.Type == "tool_finished" {
			finished[event.CallID] = event
		}
		return nil
	}))
	if err != nil || out.ModelCalls != 3 || out.ToolCalls != 3 || len(out.Output) == 0 {
		t.Fatalf("reference recovery failed: %+v %v", out, err)
	}
	if finished["wrong-intent"].Status != "rejected" || len(finished["wrong-intent"].EvidenceRefs) != 0 || finished["correct-intent"].Status != "succeeded" {
		t.Fatalf("incorrect tool records: %+v", finished)
	}
}
