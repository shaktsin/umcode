package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shaktsin/umcode/internal/plugins"
	"github.com/shaktsin/umcode/internal/protocol"
	"github.com/shaktsin/umcode/internal/secrets"
	"github.com/shaktsin/umcode/internal/skills"
	"github.com/shaktsin/umcode/internal/store"
)

type handler func(ctx context.Context, c *conn, params json.RawMessage) (any, error)

// bind decodes params into P and calls fn.
func bind[P any](fn func(ctx context.Context, c *conn, p P) (any, error)) handler {
	return func(ctx context.Context, c *conn, raw json.RawMessage) (any, error) {
		var p P
		_, strict := any(&p).(json.Unmarshaler)
		if strict || len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid params: %v", err)
			}
		}
		return fn(ctx, c, p)
	}
}

type empty struct{}

type okResult struct {
	OK bool `json:"ok"`
}

func (s *Server) routes() map[string]handler {
	e := s.eng
	return map[string]handler{
		protocol.MethodInitialize: bind(func(ctx context.Context, c *conn, p protocol.InitializeParams) (any, error) {
			if major(p.ProtocolVersion) != major(protocol.Version) {
				return nil, protocol.Errorf(protocol.CodeVersionMismatch,
					"client speaks protocol %s, engine speaks %s", p.ProtocolVersion, protocol.Version)
			}
			c.admin.Store(p.Admin)
			c.initialized.Store(true)
			e.Bus.Add(c)
			return protocol.InitializeResult{EngineVersion: engineVersion(), ProtocolVersion: protocol.Version, ClientID: c.id}, nil
		}),
		protocol.MethodEngineStatus: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.Status(ctx), nil
		}),
		protocol.MethodEventsSubscribe: bind(func(ctx context.Context, c *conn, p protocol.SubscribeParams) (any, error) {
			c.subscribe(p)
			return okResult{true}, nil
		}),

		// threads
		protocol.MethodThreadStart: bind(func(ctx context.Context, c *conn, p protocol.ThreadStartParams) (any, error) {
			t, err := e.StartThread(ctx, p)
			if err == nil {
				c.follow(t.ID)
			}
			return t, err
		}),
		protocol.MethodThreadList: bind(func(ctx context.Context, c *conn, p protocol.ThreadListParams) (any, error) {
			ts, next, err := e.Store.ListThreads(ctx, p)
			if ts == nil {
				ts = []protocol.Thread{}
			}
			return protocol.ThreadListResult{Threads: ts, NextCursor: next}, err
		}),
		protocol.MethodThreadRead: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			r, err := e.ReadThread(ctx, p.ThreadID)
			if err == nil {
				c.follow(p.ThreadID)
			}
			return r, err
		}),
		protocol.MethodThreadRename: bind(func(ctx context.Context, c *conn, p protocol.ThreadRenameParams) (any, error) {
			title := strings.TrimSpace(p.Title)
			if title == "" {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "title is empty")
			}
			return e.UpdateThread(ctx, p.ThreadID, map[string]any{"title": title})
		}),
		protocol.MethodThreadPin: bind(func(ctx context.Context, c *conn, p protocol.ThreadFlagParams) (any, error) {
			return e.UpdateThread(ctx, p.ThreadID, map[string]any{"pinned": p.Value})
		}),
		protocol.MethodThreadArchive: bind(func(ctx context.Context, c *conn, p protocol.ThreadFlagParams) (any, error) {
			return e.UpdateThread(ctx, p.ThreadID, map[string]any{"archived": p.Value})
		}),
		protocol.MethodThreadDelete: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			return okResult{true}, e.DeleteThread(ctx, p.ThreadID)
		}),
		protocol.MethodThreadFork: bind(func(ctx context.Context, c *conn, p protocol.ThreadForkParams) (any, error) {
			t, err := e.ForkThread(ctx, p)
			if err == nil {
				c.follow(t.ID)
			}
			return t, err
		}),
		protocol.MethodThreadSearch: bind(func(ctx context.Context, c *conn, p protocol.ThreadSearchParams) (any, error) {
			hits, err := e.Store.SearchItems(ctx, p.Query, p.Limit)
			if hits == nil {
				hits = []protocol.SearchHit{}
			}
			return protocol.ThreadSearchResult{Hits: hits}, err
		}),
		protocol.MethodThreadExport: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			md, err := e.ExportThread(ctx, p.ThreadID)
			return protocol.ThreadExportResult{Markdown: md}, err
		}),
		protocol.MethodThreadSetSettings: bind(func(ctx context.Context, c *conn, p protocol.ThreadSetSettingsParams) (any, error) {
			return e.SetThreadSettings(ctx, p)
		}),
		protocol.MethodThreadSetApproval: bind(func(ctx context.Context, c *conn, p protocol.ThreadSetApprovalModeParams) (any, error) {
			return e.SetThreadApprovalMode(ctx, p)
		}),
		protocol.MethodTokenOptimizationGet: bind(func(ctx context.Context, c *conn, _ struct{}) (any, error) { return e.TokenOptimization(ctx) }),
		protocol.MethodTokenOptimizationSet: bind(func(ctx context.Context, c *conn, p protocol.TokenOptimizationParams) (any, error) {
			return e.SetTokenOptimization(ctx, p)
		}),
		protocol.MethodComputerUseGetDefault: bind(func(ctx context.Context, c *conn, _ struct{}) (any, error) {
			return e.ComputerUseDefault(ctx), nil
		}),
		protocol.MethodComputerUseSetDefault: bind(func(ctx context.Context, c *conn, p protocol.ComputerUseDefaultParams) (any, error) {
			return e.SetComputerUseDefault(ctx, p)
		}),
		protocol.MethodComputerUseAct: bind(func(ctx context.Context, c *conn, p protocol.ComputerUseActParams) (any, error) {
			return e.ComputerUseAct(ctx, p)
		}),
		protocol.MethodComputerUseInspect: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			return e.ComputerUseInspect(ctx, p.ThreadID)
		}),
		protocol.MethodComputerUseStop: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			return okResult{true}, e.StopComputerUse(ctx, p.ThreadID)
		}),
		protocol.MethodThreadCompact: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			return okResult{true}, e.CompactThread(ctx, p.ThreadID)
		}),

		// projects
		protocol.MethodProjectList: bind(func(ctx context.Context, c *conn, p protocol.ProjectListParams) (any, error) {
			list, err := e.Projects.List(ctx, p.IncludeArchived)
			if list == nil {
				list = []protocol.Project{}
			}
			return protocol.ProjectListResult{Projects: list}, err
		}),
		protocol.MethodProjectCreate: bind(func(ctx context.Context, c *conn, p protocol.ProjectCreateParams) (any, error) {
			return e.CreateProject(ctx, p)
		}),

		// ML Workbench P0: project-scoped model bundle persistence.
		"workbench/import/runtime": bind(func(ctx context.Context, c *conn, p protocol.ImportRuntimeParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use imported model runtimes")
			}
			return e.WorkbenchImportRuntime(ctx, p)
		}),
		"workbench/import/inspect": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchImportParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can import model architectures")
			}
			return e.InspectWorkbenchImport(ctx, p)
		}),
		"workbench/import/create": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchImportParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can import model architectures")
			}
			return e.CreateWorkbenchImport(ctx, p)
		}),
		"workbench/training/get": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchTrainingParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local training")
			}
			return e.WorkbenchTraining(ctx, "get", p)
		}),
		"workbench/runtime/get": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchRuntimeParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can inspect local Python runtimes")
			}
			return e.WorkbenchRuntime(ctx, "get", p)
		}),
		"workbench/runtime/select": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchRuntimeParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can select local Python runtimes")
			}
			return e.WorkbenchRuntime(ctx, "select", p)
		}),
		"workbench/runtime/install": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchRuntimeParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can install local Python runtimes")
			}
			return e.WorkbenchRuntime(ctx, "install", p)
		}),
		"workbench/training/start": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchTrainingParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local training")
			}
			return e.WorkbenchTraining(ctx, "start", p)
		}),
		"workbench/training/stop": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchTrainingParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local training")
			}
			return e.WorkbenchTraining(ctx, "stop", p)
		}),
		"workbench/inference/get": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "get", p)
		}),
		"workbench/inference/import": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "import", p)
		}),
		"workbench/inference/load": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "load", p)
		}),
		"workbench/inference/unload": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "unload", p)
		}),
		"workbench/inference/predict": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "predict", p)
		}),
		"workbench/inference/promote": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "promote", p)
		}),
		"workbench/inference/unpromote": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "unpromote", p)
		}),
		"workbench/inference/test-architecture": bind(func(ctx context.Context, c *conn, p protocol.WorkbenchInferenceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can use local inference")
			}
			return e.WorkbenchInference(ctx, "test-architecture", p)
		}),
		protocol.MethodWorkbenchModelList: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchModelListParams) (any, error) {
			return e.ListWorkbenchModels(ctx, p)
		}),
		protocol.MethodWorkbenchModelCreate: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchModelCreateParams) (any, error) {
			return e.CreateWorkbenchModel(ctx, p)
		}),
		protocol.MethodWorkbenchModelOpen: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchModelOpenParams) (any, error) {
			return e.OpenWorkbenchModel(ctx, p)
		}),
		protocol.MethodWorkbenchModelDelete: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchModelDeleteParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can delete models")
			}
			return e.DeleteWorkbenchModel(ctx, p)
		}),
		protocol.MethodWorkbenchGraphSave: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchGraphSaveParams) (any, error) {
			return e.SaveWorkbenchGraph(ctx, p)
		}),
		protocol.MethodWorkbenchDataGet: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchDataGetParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can manage workbench data")
			}
			return e.GetWorkbenchData(ctx, p)
		}),
		protocol.MethodWorkbenchDataImport: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchDataImportParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can manage workbench data")
			}
			return e.ImportWorkbenchData(ctx, p)
		}),
		protocol.MethodWorkbenchDataPrepare: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchDataPrepareParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can manage workbench data")
			}
			return e.PrepareWorkbenchData(ctx, p)
		}),
		protocol.MethodWorkbenchDataHuggingFace: bind(func(ctx context.Context, c *conn, p protocol.WorkbenchDataHuggingFaceParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can manage workbench data")
			}
			return e.WorkbenchHuggingFace(ctx, p)
		}),
		protocol.MethodProjectOpen: bind(func(ctx context.Context, c *conn, p protocol.ProjectIDParams) (any, error) {
			return e.OpenProject(ctx, p.ProjectID)
		}),
		protocol.MethodProjectUpdate: bind(func(ctx context.Context, c *conn, p protocol.ProjectUpdateParams) (any, error) {
			return e.UpdateProject(ctx, p)
		}),
		protocol.MethodProjectDelete: bind(func(ctx context.Context, c *conn, p protocol.ProjectIDParams) (any, error) {
			return okResult{true}, e.DeleteProject(ctx, p.ProjectID)
		}),
		protocol.MethodProjectInstructions: bind(func(ctx context.Context, c *conn, p protocol.ProjectInstructionsParams) (any, error) {
			return e.ProjectInstructions(ctx, p)
		}),
		protocol.MethodProjectScanInstructions: bind(func(ctx context.Context, c *conn, p protocol.ProjectIDParams) (any, error) {
			return e.ScanProjectInstructions(ctx, p)
		}),
		protocol.MethodProjectFiles: bind(func(ctx context.Context, c *conn, p protocol.ProjectFilesParams) (any, error) {
			return e.ProjectFiles(ctx, p)
		}),
		protocol.MethodProjectReadFile: bind(func(ctx context.Context, c *conn, p protocol.ProjectReadFileParams) (any, error) {
			return e.ProjectReadFile(ctx, p)
		}),
		protocol.MethodProjectReadArtifact: bind(func(ctx context.Context, c *conn, p protocol.ProjectReadArtifactParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can read browser artifacts")
			}
			return e.ProjectReadArtifact(ctx, p)
		}),
		protocol.MethodProjectDiff: bind(func(ctx context.Context, c *conn, p protocol.ProjectDiffParams) (any, error) {
			return e.ProjectDiff(ctx, p)
		}),
		protocol.MethodProjectRevertTurn: bind(func(ctx context.Context, c *conn, p protocol.ProjectRevertTurnParams) (any, error) {
			return e.RevertTurn(ctx, p)
		}),
		protocol.MethodProjectKeepTask: bind(func(ctx context.Context, c *conn, p protocol.TaskWorkspaceParams) (any, error) {
			return e.KeepTaskChanges(ctx, p)
		}),
		protocol.MethodProjectDiscardTask: bind(func(ctx context.Context, c *conn, p protocol.TaskWorkspaceParams) (any, error) {
			return e.DiscardTaskWorkspace(ctx, p)
		}),

		// Explicit app action; no tool or caller-supplied project path grants authority.
		protocol.MethodDelegationEnable: bind(func(ctx context.Context, c *conn, p protocol.ThreadIDParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can enable delegation")
			}
			return e.PrepareDelegation(ctx, p.ThreadID)
		}),
		// The user's answer to an agent.suggest card; enable returns the
		// delegation/enable token in the same call. App clients only.
		protocol.MethodAgentSuggestionRespond: bind(func(ctx context.Context, c *conn, p protocol.AgentSuggestionRespondParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can answer agent suggestions")
			}
			return e.RespondAgentSuggestion(ctx, p)
		}),
		// Read-only views of the activation cards' stored state (Plan 5 renders
		// cards from these after a reload, a restart or another client's
		// answer). App clients only.
		protocol.MethodAgentSuggestionGet: bind(func(ctx context.Context, c *conn, p protocol.AgentSuggestionGetParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can read agent suggestions")
			}
			return e.GetAgentSuggestion(ctx, p)
		}),
		protocol.MethodAgentPlanGet: bind(func(ctx context.Context, c *conn, p protocol.AgentPlanGetParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can read agent plan cards")
			}
			return e.GetAgentPlan(ctx, p)
		}),
		// The user's answer to an agent.propose_plan card: approve (with model
		// choices, dropped agents and limits), decline or revise. App clients only.
		protocol.MethodAgentPlanRespond: bind(func(ctx context.Context, c *conn, p protocol.AgentPlanRespondParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can answer agent plan cards")
			}
			return e.RespondAgentPlanAs(ctx, c.id, p)
		}),
		protocol.MethodDelegationList: bind(func(ctx context.Context, c *conn, p protocol.DelegationListParams) (any, error) {
			if !c.admin.Load() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can read delegation")
			}
			return e.ListDelegation(ctx, p)
		}),
		protocol.MethodDelegationFile: bind(func(ctx context.Context, c *conn, p protocol.DelegationFileParams) (any, error) {
			if !c.admin.Load() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can read delegation")
			}
			return e.ReadDelegationFile(ctx, p)
		}),
		protocol.MethodDelegationCancel: bind(func(ctx context.Context, c *conn, p protocol.DelegationCancelParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can cancel delegation")
			}
			return e.CancelDelegation(ctx, p)
		}),

		// turns
		protocol.MethodTurnDetails: bind(func(ctx context.Context, c *conn, p protocol.TurnDetailsParams) (any, error) {
			return e.TurnDetails(ctx, p)
		}),
		protocol.MethodTurnStart: bind(func(ctx context.Context, c *conn, p protocol.TurnStartParams) (any, error) {
			c.follow(p.ThreadID)
			t, err := e.StartTurn(ctx, p)
			return protocol.TurnStartResult{Turn: t}, err
		}),
		protocol.MethodTurnInterrupt: bind(func(ctx context.Context, c *conn, p protocol.TurnInterruptParams) (any, error) {
			return okResult{true}, e.InterruptTurn(p.TurnID)
		}),
		protocol.MethodPreviewList: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can list live previews")
			}
			return protocol.PreviewListResult{Previews: e.Previews.List()}, nil
		}),
		protocol.MethodPreviewStop: bind(func(ctx context.Context, c *conn, p protocol.PreviewStopParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only app clients can stop live previews")
			}
			return okResult{true}, e.Previews.Stop(p.PreviewID)
		}),

		// approvals
		protocol.MethodApprovalList: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			list, err := e.Store.ListApprovals(ctx, "pending")
			if list == nil {
				list = []protocol.Approval{}
			}
			return protocol.ApprovalListResult{Approvals: list}, err
		}),
		protocol.MethodProjectMemoryList: bind(func(ctx context.Context, c *conn, p protocol.MemoryListParams) (any, error) {
			return e.ListProjectMemory(ctx, p)
		}),
		protocol.MethodProjectMemoryCorrect: bind(func(ctx context.Context, c *conn, p protocol.MemoryChangeParams) (any, error) {
			return e.CorrectProjectMemory(ctx, p)
		}),
		protocol.MethodProjectMemoryRetire: bind(func(ctx context.Context, c *conn, p protocol.MemoryChangeParams) (any, error) {
			return e.RetireProjectMemory(ctx, p)
		}),
		protocol.MethodWorkList: bind(func(ctx context.Context, c *conn, p protocol.WorkListParams) (any, error) {
			return e.ListWorks(ctx, p.ThreadID)
		}),
		protocol.MethodWorkGet: bind(func(ctx context.Context, c *conn, p protocol.WorkGetParams) (any, error) {
			return e.GetWork(ctx, p.WorkID, p.ActiveOnly)
		}),
		protocol.MethodVaultStats: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.VaultStats(ctx)
		}),
		protocol.MethodStorageSettingsGet: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.StorageSettings(ctx)
		}),
		protocol.MethodStorageSetRetention: bind(func(ctx context.Context, c *conn, p protocol.RetentionDays) (any, error) {
			return e.SetStorageRetention(ctx, p)
		}),
		protocol.MethodStorageCleanup: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.CleanupStorage(ctx)
		}),
		protocol.MethodApprovalRespond: bind(func(ctx context.Context, c *conn, p protocol.ApprovalRespondParams) (any, error) {
			if !c.IsAdmin() {
				return nil, protocol.Errorf(protocol.CodeInvalidRequest, "only admin clients can answer approvals")
			}
			return e.RespondApproval(ctx, p.ApprovalID, p.Approve, p.Remember, c.id)
		}),

		// providers and models
		protocol.MethodProviderList: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			ps, err := e.Providers(ctx)
			return protocol.ProviderListResult{Providers: ps}, err
		}),
		protocol.MethodModelCapacityGet: bind(func(ctx context.Context, c *conn, p protocol.ModelCapacityParams) (any, error) {
			return e.ModelCapacity(ctx, p)
		}),
		protocol.MethodModelCapacitySet: bind(func(ctx context.Context, c *conn, p protocol.ModelCapacityParams) (any, error) {
			return e.SetModelCapacity(ctx, p)
		}),
		protocol.MethodModelList: bind(func(ctx context.Context, c *conn, p protocol.ModelListParams) (any, error) {
			ms, err := e.Catalog.List(ctx, p.Provider, p.IncludeHidden)
			if ms == nil {
				ms = []protocol.Model{}
			}
			if err != nil {
				return nil, err
			}
			local, err := e.LocalWorkbenchModels(ctx, p.Provider)
			ms = append(ms, local...)
			return protocol.ModelListResult{Models: ms}, err
		}),
		protocol.MethodModelSetHidden: bind(func(ctx context.Context, c *conn, p protocol.ModelSetHiddenParams) (any, error) {
			return okResult{true}, e.Store.SetModelHidden(ctx, p.Provider, p.Model, p.Hidden)
		}),
		protocol.MethodModelSetPrice: bind(func(ctx context.Context, c *conn, p protocol.ModelSetPriceParams) (any, error) {
			if p.InputPerMTok < 0 || p.OutputPerMTok < 0 || p.CachedInputPerMTok < 0 {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "prices must be >= 0")
			}
			return okResult{true}, e.Store.SetModelPrice(ctx, p)
		}),
		"jev/keyStatus": bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.JevKeyStatus()
		}),
		"jev/setKey": bind(func(ctx context.Context, c *conn, p struct {
			Key string `json:"key"`
		}) (any, error) { return okResult{true}, e.SetJevKey(p.Key) }),
		"jev/removeKey": bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return okResult{true}, e.RemoveJevKey()
		}),
		"jev/review": bind(func(ctx context.Context, c *conn, p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
		}) (any, error) { return e.ReviewWithJev(ctx, p.ThreadID, p.TurnID) }),
		protocol.MethodRoutingGet: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.RoutingConfig(), nil
		}),
		protocol.MethodRoutingSet: bind(func(ctx context.Context, c *conn, p protocol.RoutingConfig) (any, error) {
			cfg, err := e.SetRoutingConfig(ctx, p)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			return cfg, nil
		}),
		protocol.MethodModelRoute: bind(func(ctx context.Context, c *conn, p protocol.ModelRouteParams) (any, error) {
			return e.RoutePreview(ctx, p)
		}),
		protocol.MethodModelHealth: bind(func(ctx context.Context, c *conn, p protocol.ModelHealthParams) (any, error) {
			if p.Clear != nil {
				if err := e.ClearCooldown(ctx, p.Clear.Provider, p.Clear.Model, p.Clear.CredentialID); err != nil {
					return nil, err
				}
			}
			return e.ModelHealth(ctx)
		}),
		protocol.MethodModelRefresh: bind(func(ctx context.Context, c *conn, p protocol.ModelRefreshParams) (any, error) {
			return e.RefreshModels(ctx, p.CredentialID)
		}),

		// API keys
		protocol.MethodCredentialList: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			cs, err := e.Creds.List(ctx)
			if cs == nil {
				cs = []protocol.Credential{}
			}
			return protocol.CredentialListResult{Credentials: cs}, err
		}),
		protocol.MethodCredentialAdd: bind(func(ctx context.Context, c *conn, p protocol.CredentialAddParams) (any, error) {
			cred, err := e.Creds.Add(ctx, p)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			return cred, nil
		}),
		protocol.MethodChatGPTSignInStart: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			res, err := e.Creds.StartChatGPTSignIn(ctx)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
			}
			return res, nil
		}),
		protocol.MethodChatGPTSignInCancel: bind(func(ctx context.Context, c *conn, p protocol.ChatGPTSignInCancelParams) (any, error) {
			e.Creds.CancelChatGPTSignIn(p.SessionID)
			return okResult{true}, nil
		}),
		protocol.MethodCredentialTest: bind(func(ctx context.Context, c *conn, p protocol.CredentialIDParams) (any, error) {
			return e.Creds.Test(ctx, p.CredentialID)
		}),
		protocol.MethodCredentialUpdate: bind(func(ctx context.Context, c *conn, p protocol.CredentialUpdateParams) (any, error) {
			return e.Creds.Update(ctx, p)
		}),
		protocol.MethodCredentialRotate: bind(func(ctx context.Context, c *conn, p protocol.CredentialRotateParams) (any, error) {
			return e.Creds.Rotate(ctx, p.CredentialID, p.Secret)
		}),
		protocol.MethodCredentialDelete: bind(func(ctx context.Context, c *conn, p protocol.CredentialIDParams) (any, error) {
			return okResult{true}, e.Creds.Delete(ctx, p.CredentialID)
		}),

		// usage
		protocol.MethodUsageSummary: bind(func(ctx context.Context, c *conn, p protocol.UsageSummaryParams) (any, error) {
			r, err := e.UsageSummary(ctx, p)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			if r.Rows == nil {
				r.Rows = []protocol.UsageRow{}
			}
			return r, nil
		}),
		protocol.MethodUsageSetBudget: bind(func(ctx context.Context, c *conn, p protocol.UsageSetBudgetParams) (any, error) {
			return okResult{true}, e.Creds.SetBudget(ctx, p)
		}),

		// scheduled tasks
		protocol.MethodTaskList: bind(func(ctx context.Context, c *conn, p protocol.TaskListParams) (any, error) {
			list, err := e.Store.ListTasks(ctx, p.Status)
			if list == nil {
				list = []protocol.Task{}
			}
			return protocol.TaskListResult{Tasks: list}, err
		}),
		protocol.MethodTaskCreate: bind(func(ctx context.Context, c *conn, p protocol.TaskCreateParams) (any, error) {
			t, err := e.Tasks.Create(ctx, p, c.id)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			return t, nil
		}),
		protocol.MethodTaskCancel: bind(func(ctx context.Context, c *conn, p protocol.TaskIDParams) (any, error) {
			return e.Tasks.Cancel(ctx, p.TaskID)
		}),
		protocol.MethodTaskRunNow: bind(func(ctx context.Context, c *conn, p protocol.TaskIDParams) (any, error) {
			return e.Tasks.RunNow(ctx, p.TaskID)
		}),
		protocol.MethodTaskRuns: bind(func(ctx context.Context, c *conn, p protocol.TaskIDParams) (any, error) {
			runs, err := e.Store.ListTaskRuns(ctx, p.TaskID, 50)
			if runs == nil {
				runs = []protocol.TaskRun{}
			}
			return protocol.TaskRunsResult{Runs: runs}, err
		}),

		// skills
		protocol.MethodSkillList: bind(func(ctx context.Context, c *conn, p protocol.SkillListParams) (any, error) {
			if e.Plugins != nil {
				snapshot, err := e.Plugins.Acquire(ctx, p.ProjectID)
				if err != nil {
					return nil, err
				}
				defer snapshot.Release()
				ctx = skills.WithSnapshot(ctx, snapshot.SkillSnapshot())
			}
			res := protocol.SkillListResult{Skills: []protocol.SkillInfo{}, Dirs: e.Skills.Dirs()}
			for _, sk := range e.Skills.ListContext(ctx) {
				res.Skills = append(res.Skills, skillInfo(e.Skills, sk))
			}
			return res, nil
		}),
		protocol.MethodSkillGet: bind(func(ctx context.Context, c *conn, p protocol.SkillNameParams) (any, error) {
			if e.Plugins != nil {
				snapshot, err := e.Plugins.Acquire(ctx, p.ProjectID)
				if err != nil {
					return nil, err
				}
				defer snapshot.Release()
				ctx = skills.WithSnapshot(ctx, snapshot.SkillSnapshot())
			}
			sk, ok := e.Skills.GetContext(ctx, p.Name)
			if !ok {
				return nil, protocol.Errorf(protocol.CodeNotFound, "skill %q is not installed", p.Name)
			}
			detail, _ := json.Marshal(sk.Scripts)
			return protocol.SkillGetResult{Skill: skillInfo(e.Skills, sk), Instructions: sk.Body, ScriptsJSON: detail}, nil
		}),
		protocol.MethodSkillInstall: bind(func(ctx context.Context, c *conn, p protocol.SkillInstallParams) (any, error) {
			sk, err := e.Skills.Install(ctx, p.Source, p.Name)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			_ = e.Store.Audit(ctx, "skill.install", map[string]any{"name": sk.Name, "source": p.Source})
			return skillInfo(e.Skills, sk), nil
		}),
		protocol.MethodSkillRemove: bind(func(ctx context.Context, c *conn, p protocol.SkillNameParams) (any, error) {
			if err := e.Skills.Remove(p.Name); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			_ = e.Store.Audit(ctx, "skill.remove", map[string]any{"name": p.Name})
			return okResult{true}, nil
		}),

		// plugins
		protocol.MethodPluginInspect: bind(func(ctx context.Context, c *conn, p protocol.PluginInspectParams) (any, error) {
			inspection, err := e.Installer.Inspect(ctx, plugins.InspectRequest{Source: p.Source, Mode: plugins.InstallMode(p.Mode)})
			if err != nil {
				return nil, pluginRPCError(err, "")
			}
			_ = e.Store.Audit(ctx, "plugin.inspect", map[string]any{"source": inspection.Source, "mode": inspection.Mode, "plugin": inspection.Package.ID})
			return pluginInspection(inspection), nil
		}),
		protocol.MethodPluginInstall: bind(func(ctx context.Context, c *conn, p protocol.PluginInstallParams) (any, error) {
			installed, err := e.Installer.Install(ctx, p.Token, p.ProjectID)
			if err != nil {
				return nil, pluginRPCError(err, "")
			}
			if p.ProjectID != "" {
				e.Plugins.Invalidate(p.ProjectID)
			}
			_ = e.Store.Audit(ctx, "plugin.install", map[string]any{"plugin": installed.ID, "project": p.ProjectID, "mode": installed.Mode})
			return pluginInfo(ctx, e.Store, e.Secrets, e.Plugins, installed, p.ProjectID)
		}),
		protocol.MethodPluginList: bind(func(ctx context.Context, c *conn, p protocol.PluginListParams) (any, error) {
			installed, err := e.Store.ListPluginInstallations(ctx)
			if err != nil {
				return nil, err
			}
			result := protocol.PluginListResult{Plugins: []protocol.PluginInfo{}}
			for _, installation := range installed {
				info, infoErr := pluginInfo(ctx, e.Store, e.Secrets, e.Plugins, installation, p.ProjectID)
				if infoErr != nil {
					return nil, pluginRPCError(infoErr, installation.ID)
				}
				result.Plugins = append(result.Plugins, info)
			}
			return result, nil
		}),
		protocol.MethodPluginGet: bind(func(ctx context.Context, c *conn, p protocol.PluginGetParams) (any, error) {
			installed, err := e.Store.GetPluginInstallation(ctx, p.PluginID)
			if err != nil {
				return nil, pluginRPCError(err, p.PluginID)
			}
			return pluginInfo(ctx, e.Store, e.Secrets, e.Plugins, installed, p.ProjectID)
		}),
		protocol.MethodPluginSetEnabled: bind(func(ctx context.Context, c *conn, p protocol.PluginSetEnabledParams) (any, error) {
			if p.PluginID == "" || p.ProjectID == "" {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "pluginId and projectId are required")
			}
			activate, finishMutation := e.Plugins.BeginLifecycleMutation()
			defer finishMutation()
			current, err := e.Store.ProjectPlugin(ctx, p.ProjectID, p.PluginID)
			hadCurrent := err == nil
			if errors.Is(err, store.ErrNotFound) {
				current = store.ProjectPlugin{ProjectID: p.ProjectID, PluginID: p.PluginID, Settings: map[string]any{}}
			} else if err != nil {
				return nil, err
			}
			previous := current
			current.Enabled = p.Enabled
			if err := e.Store.SetProjectPlugin(ctx, current); err != nil {
				return nil, err
			}
			if err := activate(ctx, []string{p.ProjectID}); err != nil {
				if hadCurrent {
					_ = e.Store.SetProjectPlugin(ctx, previous)
				} else {
					previous.Enabled = false
					_ = e.Store.SetProjectPlugin(ctx, previous)
				}
				_ = activate(ctx, []string{p.ProjectID})
				return nil, pluginRPCError(&plugins.Error{Diagnostic: plugins.Diagnostic{Phase: "activate", Code: "activate/required_component", Severity: plugins.SeverityError, Message: "plugin activation failed: " + err.Error(), Remediation: "Fix the required component before enabling the plugin."}, Cause: err}, p.PluginID)
			}
			_ = e.Store.Audit(ctx, "plugin.set_enabled", map[string]any{"plugin": p.PluginID, "project": p.ProjectID, "enabled": p.Enabled})
			installed, err := e.Store.GetPluginInstallation(ctx, p.PluginID)
			if err != nil {
				return nil, err
			}
			return pluginInfo(ctx, e.Store, e.Secrets, e.Plugins, installed, p.ProjectID)
		}),
		protocol.MethodPluginConfigure: bind(func(ctx context.Context, c *conn, p protocol.PluginConfigureParams) (any, error) {
			activate, finishMutation := e.Plugins.BeginLifecycleMutation()
			defer finishMutation()
			installed, err := e.Store.GetPluginInstallation(ctx, p.PluginID)
			if err != nil {
				return nil, pluginRPCError(err, p.PluginID)
			}
			pkg, err := plugins.LoadPackage(installed.Root)
			if err != nil {
				return nil, pluginRPCError(err, p.PluginID)
			}
			if err := validatePluginConfiguration(e.Secrets, p.PluginID, pkg, p.Settings, p.Secrets); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			current, err := e.Store.ProjectPlugin(ctx, p.ProjectID, p.PluginID)
			if errors.Is(err, store.ErrNotFound) {
				current = store.ProjectPlugin{ProjectID: p.ProjectID, PluginID: p.PluginID, Enabled: false}
			} else if err != nil {
				return nil, err
			}
			previous := current
			rollbackSecrets, err := configurePluginSecrets(e.Secrets, p.PluginID, pkg, p.Secrets)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			current.Settings = p.Settings
			if current.Settings == nil {
				current.Settings = map[string]any{}
			}
			if err := e.Store.SetProjectPlugin(ctx, current); err != nil {
				rollbackSecrets()
				return nil, err
			}
			if current.Enabled {
				if err := activate(ctx, []string{p.ProjectID}); err != nil {
					_ = e.Store.SetProjectPlugin(ctx, previous)
					rollbackSecrets()
					_ = activate(ctx, []string{p.ProjectID})
					return nil, pluginRPCError(&plugins.Error{Diagnostic: plugins.Diagnostic{Phase: "activate", Code: "activate/configuration", Severity: plugins.SeverityError, Message: "plugin configuration could not activate: " + err.Error(), Remediation: "Correct the plugin settings and try again."}, Cause: err}, p.PluginID)
				}
			} else {
				e.Plugins.Invalidate(p.ProjectID)
			}
			_ = e.Store.Audit(ctx, "plugin.configure", map[string]any{"plugin": p.PluginID, "project": p.ProjectID, "settingNames": sortedKeys(p.Settings), "secretNames": sortedKeys(p.Secrets)})
			return pluginInfo(ctx, e.Store, e.Secrets, e.Plugins, installed, p.ProjectID)
		}),
		protocol.MethodPluginReload: bind(func(ctx context.Context, c *conn, p protocol.PluginIDParams) (any, error) {
			updated, err := e.Installer.Reload(ctx, p.PluginID)
			if err != nil {
				return nil, pluginRPCError(err, p.PluginID)
			}
			projects, err := e.Store.ProjectsUsingPlugin(ctx, p.PluginID)
			if err != nil {
				return nil, err
			}
			for _, projectID := range projects {
				e.Plugins.Invalidate(projectID)
			}
			_ = e.Store.Audit(ctx, "plugin.reload", map[string]any{"plugin": p.PluginID})
			return pluginInfo(ctx, e.Store, e.Secrets, e.Plugins, updated, "")
		}),
		protocol.MethodPluginUninstall: bind(func(ctx context.Context, c *conn, p protocol.PluginUninstallParams) (any, error) {
			err := e.Installer.UninstallWithCleanup(ctx, p.PluginID, p.DisableProjects, func(installed store.PluginInstallation) error {
				pkg, err := plugins.LoadPackage(installed.Root)
				if err != nil {
					return err
				}
				type savedSecret struct{ name, value string }
				var saved []savedSecret
				for _, setting := range pkg.Settings {
					if !setting.Secret {
						continue
					}
					value, err := e.Secrets.Get("plugin/" + p.PluginID + "/" + setting.Name)
					if errors.Is(err, secrets.ErrNotFound) {
						continue
					}
					if err != nil {
						return err
					}
					saved = append(saved, savedSecret{setting.Name, value})
				}
				for _, item := range saved {
					if err := e.Secrets.Delete("plugin/" + p.PluginID + "/" + item.name); err != nil {
						for _, restore := range saved {
							_ = e.Secrets.Set("plugin/"+p.PluginID+"/"+restore.name, restore.value)
						}
						return err
					}
				}
				return nil
			})
			if err != nil {
				return nil, pluginRPCError(err, p.PluginID)
			}
			_ = e.Store.Audit(ctx, "plugin.uninstall", map[string]any{"plugin": p.PluginID, "disabledProjects": p.DisableProjects})
			return okResult{true}, nil
		}),

		// MCP and tools
		protocol.MethodMCPList: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			res := protocol.MCPListResult{Servers: []protocol.MCPServer{}}
			for _, s := range e.MCP.List() {
				res.Servers = append(res.Servers, protocol.MCPServer{Name: s.Name, Transport: s.Transport, Status: s.Status,
					Error: s.Error, ServerName: s.ServerName, ServerVersion: s.ServerVersion, Tools: s.Tools})
			}
			return res, nil
		}),
		protocol.MethodMCPRestart: bind(func(ctx context.Context, c *conn, p protocol.MCPRestartParams) (any, error) {
			if err := e.MCP.Restart(p.Name); err != nil {
				return nil, protocol.Errorf(protocol.CodeProviderError, "%v", err)
			}
			return okResult{true}, nil
		}),
		protocol.MethodToolList: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			res := protocol.ToolListResult{Tools: []protocol.ToolInfo{}}
			for _, t := range e.Tools.All() {
				src := "builtin"
				switch {
				case strings.HasPrefix(t.Name(), "mcp_"):
					src = "mcp"
				case strings.HasPrefix(t.Name(), "skill."):
					src = "skill"
				case strings.HasPrefix(t.Name(), "task."):
					src = "task"
				}
				res.Tools = append(res.Tools, protocol.ToolInfo{Name: t.Name(), Description: t.Description(), Schema: t.Schema(), Source: src})
			}
			return res, nil
		}),

		// complexity
		protocol.MethodComplexityGetDefaults: bind(func(ctx context.Context, c *conn, _ empty) (any, error) {
			return e.ComplexityDefaults(), nil
		}),
		protocol.MethodComplexitySetDefaults: bind(func(ctx context.Context, c *conn, p protocol.ComplexityDefaults) (any, error) {
			d, err := e.SetComplexityDefaults(ctx, p)
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
			}
			return d, nil
		}),
	}
}

func major(v string) string {
	if i := strings.IndexByte(v, '.'); i >= 0 {
		return v[:i]
	}
	return v
}

func skillInfo(reg *skills.Registry, sk *skills.Skill) protocol.SkillInfo {
	info := protocol.SkillInfo{Name: sk.Name, Description: sk.Description, Version: sk.Version, Runtime: sk.Runtime.Type,
		RiskLevel: sk.RiskLevel, Dir: sk.Dir, Error: sk.Error, Scripts: []string{}}
	for n := range sk.Scripts {
		info.Scripts = append(info.Scripts, n)
	}
	sort.Strings(info.Scripts)
	root, _ := filepath.Abs(skills.InstallDir(reg.Config()))
	dir, _ := filepath.Abs(sk.Dir)
	info.Removable = filepath.Dir(dir) == root
	return info
}

func pluginInspection(inspection plugins.Inspection) protocol.PluginInspection {
	info := pluginPackageInfo(inspection.Package)
	info.Source, info.Mode = inspection.Source, string(inspection.Mode)
	return protocol.PluginInspection{
		Token: inspection.Token, ExpiresAt: inspection.ExpiresAt, Source: inspection.Source,
		Mode: string(inspection.Mode), Digest: inspection.Digest, RequiresApproval: inspection.RequiresApproval,
		Plugin: info, Diagnostics: pluginDiagnostics(inspection.Package.Diagnostics),
	}
}

func pluginInfo(ctx context.Context, st *store.Store, secretStore secrets.Store, manager *plugins.Manager, installed store.PluginInstallation, projectID string) (protocol.PluginInfo, error) {
	pkg, err := plugins.LoadPackage(installed.Root)
	if err != nil {
		return protocol.PluginInfo{}, err
	}
	info := pluginPackageInfo(pkg)
	info.ID, info.Source, info.Mode = installed.ID, installed.Source, installed.Mode
	info.InstalledAt, info.UpdatedAt = installed.InstalledAt, installed.UpdatedAt
	if projectID != "" {
		projectPlugin, projectErr := st.ProjectPlugin(ctx, projectID, installed.ID)
		if projectErr == nil {
			info.Enabled, info.Settings = projectPlugin.Enabled, projectPlugin.Settings
		} else if !errors.Is(projectErr, store.ErrNotFound) {
			return protocol.PluginInfo{}, projectErr
		}
	}
	if info.Settings == nil {
		info.Settings = map[string]any{}
	}
	if manager != nil && projectID != "" {
		componentHealth := manager.ComponentHealth(projectID, installed.ID)
		if len(componentHealth) == 0 {
			persisted, healthErr := st.ListPluginComponentHealth(ctx, installed.ID, projectID)
			if healthErr != nil {
				return protocol.PluginInfo{}, healthErr
			}
			componentHealth = make(map[string]plugins.ComponentHealth, len(persisted))
			for _, health := range persisted {
				componentHealth[health.Component] = plugins.ComponentHealth{Status: health.Status, Error: health.Error}
			}
		}
		for index := range info.Components {
			if health, ok := componentHealth[info.Components[index].Kind+":"+info.Components[index].Name]; ok {
				info.Components[index].Health = health.Status
				info.Components[index].Error = health.Error
			}
		}
	}
	runs, err := st.ListPluginHookRuns(ctx, installed.ID, projectID, "", 20)
	if err != nil {
		return protocol.PluginInfo{}, err
	}
	for _, run := range runs {
		if run.Status == "failed" {
			info.HookFailures = append(info.HookFailures, protocol.PluginHookFailureInfo{PluginVersion: run.PluginVersion, Event: run.Event, Error: run.Error, CreatedAt: run.CreatedAt})
		}
	}
	info.Health = pluginHealth(info, secretStore, installed.ID)
	return info, nil
}

func pluginPackageInfo(pkg plugins.Package) protocol.PluginInfo {
	info := protocol.PluginInfo{ID: pkg.ID, Name: pkg.Name, Version: pkg.Version, Format: string(pkg.Format), Settings: map[string]any{}, Health: "healthy",
		Components: []protocol.PluginComponentInfo{}, Diagnostics: pluginDiagnostics(pkg.Diagnostics), Schema: []protocol.PluginSettingInfo{}, Executables: []protocol.PluginExecutableInfo{}, HookFailures: []protocol.PluginHookFailureInfo{}}
	for _, component := range pkg.Components {
		health := "available"
		if !component.Supported {
			health = "unsupported"
		}
		info.Components = append(info.Components, protocol.PluginComponentInfo{Kind: component.Kind, Name: component.Name, Path: component.Path, Required: component.Required, Supported: component.Supported, Health: health})
	}
	for _, setting := range pkg.Settings {
		info.Schema = append(info.Schema, protocol.PluginSettingInfo{Name: setting.Name, Description: setting.Description, Type: setting.Type, Required: setting.Required, Secret: setting.Secret})
	}
	for _, component := range pkg.MCPServers {
		command := component.Config.Command
		if component.Config.Transport == "http" {
			command = component.Config.URL
		}
		info.Executables = append(info.Executables, protocol.PluginExecutableInfo{Kind: "mcp", Name: component.Name, Command: command, Args: append([]string(nil), component.Config.Args...), Required: component.Required})
	}
	for _, declaration := range pkg.Hooks {
		info.Executables = append(info.Executables, protocol.PluginExecutableInfo{Kind: "hook", Name: string(declaration.Event), Command: declaration.Command, Args: append([]string(nil), declaration.Args...), Required: declaration.Required})
	}
	info.Health = pluginHealth(info, nil, "")
	return info
}

func pluginHealth(info protocol.PluginInfo, secretStore secrets.Store, pluginID string) string {
	if len(info.HookFailures) > 0 {
		return "partially_unavailable"
	}
	for _, component := range info.Components {
		if component.Health == "failed" || component.Health == "stopped" {
			return "partially_unavailable"
		}
	}
	for _, diagnostic := range info.Diagnostics {
		if diagnostic.Severity == "error" {
			return "activation_failed"
		}
	}
	for _, setting := range info.Schema {
		if !setting.Required {
			continue
		}
		if setting.Secret {
			if secretStore == nil {
				return "configuration_required"
			}
			if value, err := secretStore.Get(pluginSecretKey(pluginID, setting.Name)); err != nil || value == "" {
				return "configuration_required"
			}
			continue
		}
		value, ok := info.Settings[setting.Name]
		if !ok || value == nil || value == "" {
			return "configuration_required"
		}
	}
	if len(info.Diagnostics) > 0 {
		return "compatibility_warning"
	}
	return "healthy"
}

func pluginDiagnostics(diagnostics []plugins.Diagnostic) []protocol.PluginDiagnostic {
	result := make([]protocol.PluginDiagnostic, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		result = append(result, protocol.PluginDiagnostic{Code: diagnostic.Code, Phase: diagnostic.Phase, Severity: string(diagnostic.Severity), Component: diagnostic.Component, Message: diagnostic.Message, Remediation: diagnostic.Remediation})
	}
	return result
}

func pluginRPCError(err error, pluginID string) error {
	var pluginErr *plugins.Error
	if errors.As(err, &pluginErr) {
		data, _ := json.Marshal(protocol.PluginErrorData{Phase: pluginErr.Diagnostic.Phase, Code: pluginErr.Diagnostic.Code,
			PluginID: pluginID, Component: pluginErr.Diagnostic.Component, Remediation: pluginErr.Diagnostic.Remediation})
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: pluginErr.Error(), Data: data}
	}
	if errors.Is(err, store.ErrNotFound) {
		data, _ := json.Marshal(protocol.PluginErrorData{Phase: "lookup", Code: "plugin/not_found", PluginID: pluginID, Remediation: "Install the plugin or choose an installed plugin ID."})
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "plugin is not installed", Data: data}
	}
	return err
}

func validatePluginConfiguration(secretStore secrets.Store, pluginID string, pkg plugins.Package, settings map[string]any, secretValues map[string]string) error {
	declared := make(map[string]plugins.Setting, len(pkg.Settings))
	for _, setting := range pkg.Settings {
		declared[setting.Name] = setting
	}
	for name, value := range settings {
		setting, ok := declared[name]
		if !ok {
			return fmt.Errorf("%s is not a declared plugin setting", name)
		}
		if setting.Secret {
			return fmt.Errorf("%s is secret and must be provided through secrets", name)
		}
		if !pluginSettingTypeMatches(setting.Type, value) {
			return fmt.Errorf("%s must be %s", name, normalizedPluginSettingType(setting.Type))
		}
	}
	for name := range secretValues {
		setting, ok := declared[name]
		if !ok || !setting.Secret {
			return fmt.Errorf("%s is not a declared secret setting", name)
		}
	}
	for _, setting := range pkg.Settings {
		if !setting.Required {
			continue
		}
		if !setting.Secret {
			if value, ok := settings[setting.Name]; !ok || value == nil || value == "" {
				return fmt.Errorf("required setting %s is missing", setting.Name)
			}
			continue
		}
		if value, supplied := secretValues[setting.Name]; supplied {
			if value == "" {
				return fmt.Errorf("required secret %s cannot be empty", setting.Name)
			}
			continue
		}
		if _, err := secretStore.Get(pluginSecretKey(pluginID, setting.Name)); err != nil {
			return fmt.Errorf("required secret %s is missing", setting.Name)
		}
	}
	return nil
}

func normalizedPluginSettingType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "string"
	}
	return value
}

func pluginSettingTypeMatches(kind string, value any) bool {
	switch normalizedPluginSettingType(kind) {
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean", "bool":
		_, ok := value.(bool)
		return ok
	case "number":
		switch value.(type) {
		case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return true
		}
	case "integer", "int":
		switch number := value.(type) {
		case float64:
			return number == float64(int64(number))
		case float32:
			return number == float32(int64(number))
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return true
		}
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	}
	return false
}

func pluginSecretKey(pluginID, name string) string { return "plugin/" + pluginID + "/" + name }

func configurePluginSecrets(secretStore secrets.Store, pluginID string, pkg plugins.Package, values map[string]string) (func(), error) {
	if len(values) == 0 {
		return func() {}, nil
	}
	allowed := map[string]bool{}
	for _, setting := range pkg.Settings {
		if setting.Secret {
			allowed[setting.Name] = true
		}
	}
	type priorValue struct {
		value string
		found bool
	}
	prior := make(map[string]priorValue, len(values))
	rollback := func() {
		for name, old := range prior {
			key := pluginSecretKey(pluginID, name)
			if old.found {
				_ = secretStore.Set(key, old.value)
			} else {
				_ = secretStore.Delete(key)
			}
		}
	}
	for name, value := range values {
		if !allowed[name] {
			rollback()
			return nil, fmt.Errorf("%s is not a declared secret setting", name)
		}
		key := pluginSecretKey(pluginID, name)
		old, err := secretStore.Get(key)
		prior[name] = priorValue{value: old, found: err == nil}
		if value == "" {
			if err := secretStore.Delete(key); err != nil {
				rollback()
				return nil, err
			}
		} else if err := secretStore.Set(key, value); err != nil {
			rollback()
			return nil, err
		}
	}
	return rollback, nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
