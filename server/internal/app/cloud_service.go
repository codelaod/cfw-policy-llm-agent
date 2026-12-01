package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"sort"
	"strings"

	"cfw-policy-llm-agent/server/internal/aliyuncollector"
	"cfw-policy-llm-agent/server/internal/audit"
	"cfw-policy-llm-agent/server/internal/domain"
	"cfw-policy-llm-agent/server/internal/outbound"
	"cfw-policy-llm-agent/server/internal/storage"
)

// CloudReader is internal to accepted cloud jobs. A model or HTTP handler can
// never obtain this interface, credentials, an endpoint, or operation selection.
type CloudReader interface {
	aliyuncollector.Reader
	VerifyIdentity(context.Context) error
}

type CloudService struct {
	Grant           storage.ConnectionGrant
	Freshness       DataFreshnessPolicy
	DiscoveryConfig aliyuncollector.Config
	ResolveScope    func(string, string, []domain.Resource) (aliyuncollector.Config, error)
	Store           *storage.Store
	SourceRef       string
	ConfigRevision  string
	Configured      bool
	Ready           bool
	SensitiveValues []string
	Scopes          map[string]aliyuncollector.Config
	NewReader       func(context.Context, string) (CloudReader, error)
	collect         func(context.Context, CloudReader, aliyuncollector.Config, domain.Selection) (aliyuncollector.Collection, error)
}

type CollectionAsset struct {
	ID     string `json:"id"`
	Region string `json:"region"`
}
type CollectionScope struct {
	Scope  domain.Scope      `json:"scope"`
	Assets []CollectionAsset `json:"assets"`
}
type CollectionOptions struct {
	SourceRef        string            `json:"source_ref"`
	Configured       bool              `json:"configured"`
	Available        bool              `json:"available"`
	IdentityVerified bool              `json:"identity_verified"`
	Scopes           []CollectionScope `json:"scopes"`
}

// Options uses configured selections and previously observed local resource IDs.
func (s *CloudService) Options(ctx context.Context) (CollectionOptions, error) {
	out := CollectionOptions{Scopes: []CollectionScope{}}
	if s == nil {
		return out, nil
	}
	out.SourceRef, out.Configured, out.Available = s.SourceRef, s.Configured, s.Ready
	refs := make([]string, 0, len(s.Scopes))
	for ref := range s.Scopes {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	var catalogue map[string]string
	for _, ref := range refs {
		cfg := s.Scopes[ref]
		item := CollectionScope{Scope: cfg.Scope, Assets: []CollectionAsset{}}
		regions := cfg.AssetRegions
		if s.usesCollectionCatalogue(cfg) {
			if catalogue == nil {
				var err error
				catalogue, err = s.collectionAssetRegions(ctx)
				if err != nil {
					return CollectionOptions{}, err
				}
			}
			regions = catalogue
		}
		ids := make([]string, 0, len(regions))
		for id := range regions {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			item.Assets = append(item.Assets, CollectionAsset{ID: id, Region: regions[id]})
		}
		out.Scopes = append(out.Scopes, item)
	}
	return out, nil
}

func (s *CloudService) usesCollectionCatalogue(cfg aliyuncollector.Config) bool {
	return cfg.Scope.Boundary == "internet" && len(cfg.AssetRegions) == 0 && s.ResolveScope != nil
}

func (s *CloudService) collectionAssetRegions(ctx context.Context) (map[string]string, error) {
	regions := map[string]string{}
	ambiguous := map[string]bool{}
	filter := storage.ResourceFilter{SourceRef: s.SourceRef, AccountRef: s.Grant.AccountRef, ResourceType: "ecs", Regions: s.Grant.Regions}
	if filter.AccountRef == "" || len(filter.Regions) == 0 {
		return regions, nil
	}
	for cursor := ""; ; {
		page, err := s.Store.SearchResources(ctx, filter, cursor, 100)
		if err != nil {
			return nil, err
		}
		for _, asset := range page.Items {
			if asset.Provider != "aliyun" || asset.Source != "live_readonly" || asset.ResourceID == "" || ambiguous[asset.ResourceID] {
				continue
			}
			if prior := regions[asset.ResourceID]; prior != "" && prior != asset.Region {
				delete(regions, asset.ResourceID)
				ambiguous[asset.ResourceID] = true
				continue
			}
			regions[asset.ResourceID] = asset.Region
		}
		if !page.HasMore {
			return regions, nil
		}
		cursor = page.NextCursor
	}
}

func (s *CloudService) selected(scopeRef string, selection PlanSelection, maximum int, identityOnly bool, catalogue map[string]string) (aliyuncollector.Config, domain.Selection, error) {
	cfg, ok := s.Scopes[scopeRef]
	if !ok || cfg.Scope.Ref != scopeRef {
		return cfg, domain.Selection{}, ErrScopeDenied
	}
	selected := domain.Selection{Kind: selection.Kind, AssetIDs: append([]string(nil), selection.AssetIDs...)}
	if identityOnly && (selection.Kind == "" || selection.Kind == "identity_only") && len(selection.AssetIDs) == 0 && selection.GatewayRef == "" {
		return cfg, selected, nil
	}
	if selection.Kind == "gateway_policy" {
		if cfg.Scope.Boundary != "nat" || len(selection.AssetIDs) != 0 || selection.GatewayRef != cfg.Scope.GatewayRef {
			return cfg, selected, ErrScopeDenied
		}
	} else if selection.Kind == "assets" {
		if len(selection.AssetIDs) == 0 || len(selection.AssetIDs) > maximum || selection.GatewayRef != "" {
			return cfg, selected, ErrScopeDenied
		}
		regions := cfg.AssetRegions
		fromCatalogue := !identityOnly && s.usesCollectionCatalogue(cfg)
		if fromCatalogue {
			regions = catalogue
		}
		seen := map[string]bool{}
		resources := make([]domain.Resource, 0, len(selection.AssetIDs))
		for _, id := range selection.AssetIDs {
			if seen[id] || regions[id] == "" {
				return cfg, selected, ErrScopeDenied
			}
			seen[id] = true
			resources = append(resources, domain.Resource{ResourceType: "ecs", ResourceID: id, Region: regions[id]})
		}
		if fromCatalogue {
			bound, fixed, err := s.preparationConfig(cfg.Scope.Boundary, cfg.Scope.Direction, resources)
			if err != nil {
				return cfg, selected, err
			}
			if bound.Scope != cfg.Scope {
				return cfg, selected, ErrScopeDenied
			}
			return bound, fixed, nil
		}
	} else {
		return cfg, selected, storage.ErrInputInvalid
	}
	sort.Strings(selected.AssetIDs)
	return cfg, selected, nil
}

func (s *PlanService) previewCloud(ctx context.Context, req PlanRequest) (PlanPreview, error) {
	cloud := s.Cloud
	if cloud == nil || !cloud.Ready || cloud.NewReader == nil || req.DataSourceID != cloud.SourceRef {
		return PlanPreview{}, ErrSourceNotConfigured
	}
	if cloud.Store != s.Store || cloud.ConfigRevision != s.ConfigRevision {
		return PlanPreview{}, storage.ErrInputInvalid
	}
	if req.Mode != "rules_only" || req.DataPolicy.Mode != "force_refresh" || req.DataPolicy.SnapshotID != "" || req.DataPolicy.FreshAfter != "" || req.DataPolicy.AllowStaleFallback || req.EvaluationAt != "" || req.RecheckOfJobID != "" || req.DisclosurePolicyID != "" || len(req.ProfileVersionIDs) != 0 || len(req.IntentVersionIDs) != 0 || req.BaselineVersionID != audit.ProjectBaseline().Version {
		return PlanPreview{}, storage.ErrInputInvalid
	}
	conversation, err := s.Store.GetConversation(ctx, req.ConversationID)
	if err != nil {
		return PlanPreview{}, err
	}
	if conversation.Archived {
		return PlanPreview{}, storage.ErrConversationArchived
	}
	if conversation.PolicyScopeRef != req.PolicyScopeRef {
		return PlanPreview{}, ErrScopeDenied
	}
	resolved, err := s.ResolveWorkload(req.Kind)
	if err != nil {
		return PlanPreview{}, err
	}
	selectionMaximum := resolved.Limits.AssetsPerBatch
	if req.Kind == "connection_check" {
		selectionMaximum = len(req.Selection.AssetIDs)
	}
	var catalogue map[string]string
	if req.Kind == "collect" && req.Selection.Kind == "assets" && cloud.usesCollectionCatalogue(cloud.Scopes[req.PolicyScopeRef]) {
		catalogue, err = cloud.collectionAssetRegions(ctx)
		if err != nil {
			return PlanPreview{}, err
		}
	}
	cfg, selection, err := cloud.selected(req.PolicyScopeRef, req.Selection, selectionMaximum, req.Kind == "connection_check", catalogue)
	if err != nil {
		return PlanPreview{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return PlanPreview{}, storage.ErrInputInvalid
	}
	prepared := domain.Input{Scope: cfg.Scope, Selection: selection, Baseline: audit.ProjectBaseline()}
	if catalogue != nil {
		for _, id := range selection.AssetIDs {
			prepared.Assets = append(prepared.Assets, domain.Asset{ID: id, ScopeRef: cfg.Scope.Ref, ProviderResourceID: id, ResourceType: "ecs", Region: cfg.AssetRegions[id]})
		}
	}
	p, err := s.Store.SavePlan(ctx, storage.ExecutionPlan{Workload: resolved, Kind: req.Kind, ConversationID: conversation.ID, DataSourceID: cloud.SourceRef, PolicyScopeRef: cfg.Scope.Ref, Mode: "rules_only", ConversationRevision: conversation.Revision, Request: body, EffectCeiling: storage.EffectCeiling{AllowCloudReads: true}, PreparedInput: prepared, ConfigRevision: s.ConfigRevision})
	warnings := []string{"仅对显式配置的账号与所选对象执行只读请求，云端策略仍由人工修改。", "配置目录尚未核验身份或产品权限；本次任务才执行身份核对。"}
	if req.Kind == "connection_check" {
		warnings = append(warnings, "本次仅验证调用身份；产品字段、权限与完整性须由采集任务另行验证。")
	}
	return PlanPreview{ExecutionPlan: p, Gaps: []string{}, Warnings: warnings}, err
}

func cloudFailure(ctx context.Context, err error, fallback string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	code := outbound.ErrorCode(err)
	if code == "UPSTREAM_FAILURE" {
		code = fallback
	}
	return JobFailure{Code: code}
}

func (s *CloudService) Run(ctx context.Context, job storage.Job) error {
	if s == nil || !s.Ready || s.Store == nil || s.NewReader == nil {
		return JobFailure{Code: "CLOUD_NOT_CONFIGURED"}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p, err := s.Store.GetPlan(ctx, job.PlanID)
	if err != nil || p.ConsumedJobID != job.ID || p.Kind != job.Kind || (job.Kind != "collect" && job.Kind != "connection_check") || p.ConversationID != job.ConversationID || p.DataSourceID != s.SourceRef || p.ConfigRevision != s.ConfigRevision || !p.EffectCeiling.AllowCloudReads || p.EffectCeiling.AllowModelRequests {
		return workflowFailure(ctx, "CLOUD_PLAN_INVALID", false)
	}
	var request PlanRequest
	if json.Unmarshal(p.Request, &request) != nil || request.Kind != p.Kind || request.PolicyScopeRef != p.PolicyScopeRef || request.DataSourceID != p.DataSourceID {
		return workflowFailure(ctx, "CLOUD_PLAN_INVALID", false)
	}
	selectionMaximum := p.Workload.Limits.AssetsPerBatch
	if p.Kind == "connection_check" {
		selectionMaximum = len(request.Selection.AssetIDs)
	}
	frozenRegions := map[string]string{}
	for _, asset := range p.PreparedInput.Assets {
		frozenRegions[asset.ProviderResourceID] = asset.Region
	}
	cfg, selection, err := s.selected(p.PolicyScopeRef, request.Selection, selectionMaximum, p.Kind == "connection_check", frozenRegions)
	if err != nil || !reflect.DeepEqual(cfg.Scope, p.PreparedInput.Scope) || !reflect.DeepEqual(selection, p.PreparedInput.Selection) {
		return workflowFailure(ctx, "CLOUD_PLAN_INVALID", false)
	}
	reader, err := s.NewReader(ctx, job.ID)
	if err != nil {
		return cloudFailure(ctx, err, "CLOUD_CONFIGURATION_FAILED")
	}
	if err = reader.VerifyIdentity(ctx); err != nil {
		return cloudFailure(ctx, err, "CLOUD_IDENTITY_FAILED")
	}
	content := storage.CloudContent{JobID: job.ID, Kind: job.Kind, ScopeRef: p.PolicyScopeRef, SourceRef: p.DataSourceID, ConfigRevision: p.ConfigRevision, IdentityVerified: true, Observations: []storage.CloudObservation{}, Limitations: []string{}}
	if job.Kind == "connection_check" {
		content.Limitations = []string{"IDENTITY_ONLY"}
		_, err = s.Store.FinalizeCloud(ctx, job.ID, content, nil)
		if err != nil {
			return cloudFailure(ctx, err, "CLOUD_RESULT_SAVE_FAILED")
		}
		return nil
	}
	cfg.Workload = p.Workload
	var collected aliyuncollector.Collection
	if s.collect != nil {
		collected, err = s.collect(ctx, reader, cfg, selection)
	} else {
		var collector *aliyuncollector.Collector
		collector, err = aliyuncollector.New(reader, cfg)
		if err == nil {
			collected, err = collector.Collect(ctx, selection)
		}
	}
	if err != nil {
		return s.preserveCollectionFailure(ctx, job, p, cfg.Scope, collected, err)
	}
	ctx, err = audit.WithInputObjectLimits(ctx, p.Workload.Limits.AssetsPerBatch, p.Workload.Limits.MaxPolicies)
	if err != nil {
		return workflowFailure(ctx, "EXECUTION_POLICY_INVALID", false)
	}
	if err = audit.ValidateContext(ctx, collected.Input); err != nil {
		return workflowFailure(ctx, "COLLECTION_INPUT_INVALID", false)
	}
	encodedInput, err := json.Marshal(collected.Input)
	if err != nil || cloudContainsSecret(encodedInput, s.SensitiveValues) {
		return workflowFailure(ctx, "CLOUD_RESPONSE_CONTAINS_CREDENTIAL", false)
	}
	for _, artifact := range collected.Artifacts {
		query, err := json.Marshal(artifact.Query)
		if err != nil || cloudContainsSecret(query, s.SensitiveValues) || cloudContainsSecret(artifact.Body, s.SensitiveValues) {
			return workflowFailure(ctx, "CLOUD_RESPONSE_CONTAINS_CREDENTIAL", false)
		}
	}
	content, err = cloudContent(job, p, collected)
	if err != nil {
		return err
	}
	content.Limitations = append(content.Limitations, collected.Input.Completeness.KnownGaps...)
	if !collected.Input.Completeness.EnumerationComplete {
		content.Limitations = append(content.Limitations, "COLLECTION_INCOMPLETE")
	}
	if collected.Input.Completeness.ObservationConsistency != "observed_stable" {
		content.Limitations = append(content.Limitations, "CONFIGURATION_NOT_STABLE")
	}
	if _, err = s.Store.FinalizeCloud(ctx, job.ID, content, &collected.Input); err != nil {
		return s.collectionPublicationFailure(ctx, job, p, cfg.Scope, collected, "CLOUD_RESULT_SAVE_FAILED")
	}
	return nil
}

// Inspect decoded strings and keys so JSON escaping cannot hide a known server
// credential. The original provider body remains private and is never logged.
func cloudContainsSecret(body []byte, values []string) bool {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return true
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return true
	}
	var contains func(any) bool
	contains = func(value any) bool {
		switch v := value.(type) {
		case json.Number:
			return contains(v.String())
		case string:
			for _, secret := range values {
				if secret != "" && strings.Contains(v, secret) {
					return true
				}
			}
		case []any:
			for _, child := range v {
				if contains(child) {
					return true
				}
			}
		case map[string]any:
			for key, child := range v {
				if contains(key) || contains(child) {
					return true
				}
			}
		}
		return false
	}
	return contains(value)
}
