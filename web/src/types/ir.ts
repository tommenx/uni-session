// Strongly-typed Uni-Session IR v1.0 & Replay Server API interfaces.
// Mirrors internal/ir/types.go and internal/replayserver/server.go.

export type EventKind =
  | 'user_message'
  | 'assistant_message'
  | 'reasoning'
  | 'tool_call'
  | 'tool_result'
  | 'plan_update'
  | 'artifact_ref'
  | 'compaction_marker';

export type CanonicalTool =
  | 'file.read'
  | 'file.edit'
  | 'file.write'
  | 'shell.exec'
  | 'search.grep'
  | 'search.glob'
  | 'web.search'
  | 'plan.update'
  | 'subagent.call'
  | 'mcp.call'
  | 'custom.other';

export type HarnessName = 'codex' | 'workbuddy' | 'agy' | 'claude_code' | string;

export interface SourceInfo {
  harness: HarnessName;
  harness_version?: string;
  native_session_id: string;
  source_path_hash?: string;
}

export interface OwnerInfo {
  user_id?: string;
  machine_fingerprint?: string;
}

export interface WorkspaceInfo {
  cwd: string;
  git_remote?: string;
  git_branch?: string;
  git_head_sha?: string;
  dirty_files?: string[];
}

export interface SessionStats {
  turn_count: number;
  tool_call_count: number;
  input_tokens: number;
  output_tokens: number;
}

export interface RedactionInfo {
  applied: boolean;
  rules_version?: string;
  redacted_count: number;
}

export interface Manifest {
  schema_version: string;
  uni_session_id: string;
  source: SourceInfo;
  title: string;
  created_at: string;
  updated_at: string;
  owner: OwnerInfo;
  workspace: WorkspaceInfo;
  models_used: string[];
  stats: SessionStats;
  redaction: RedactionInfo;
}

export interface EventPayload {
  // Text content for user_message, assistant_message, reasoning, plan_update, compaction_marker.
  text?: string;
  attachments?: string[];

  // Tool call fields (kind === 'tool_call').
  call_id?: string;
  canonical_tool?: CanonicalTool | string;
  raw_tool_name?: string;
  canonical_args?: Record<string, unknown>;
  raw_args?: Record<string, unknown>;

  // Tool result fields (kind === 'tool_result').
  status?: 'ok' | 'error' | string;
  exit_code?: number | null;
  output_text?: string;
  truncated?: boolean;

  // Artifact reference fields (kind === 'artifact_ref').
  artifact_path?: string;
  artifact_name?: string;
  summary?: string;
}

export interface Portability {
  portable_to_api: boolean;
  replayable_as_native: boolean;
  fallback_text?: string;
}

export interface Event {
  event_id: string;
  parent_event_id?: string;
  seq: number;
  timestamp: string;
  turn_id?: string;
  kind: EventKind;
  role: 'user' | 'assistant' | 'system' | 'tool' | string;
  model?: string;
  payload: EventPayload;
  portability: Portability;
}

export interface TouchedFile {
  path: string;
  action: 'read' | 'modified' | 'created' | 'deleted' | string;
  summary?: string;
}

export interface Handoff {
  generated_at: string;
  generator: string;
  objective: string;
  completed_work: string[];
  pending_tasks: string[];
  key_decisions_and_constraints: string[];
  touched_files: TouchedFile[];
  last_known_error?: string;
}

export interface BundleSummary {
  uni_session_id: string;
  title: string;
  harness: HarnessName;
  native_session_id: string;
  created_at: string;
  updated_at: string;
  cwd: string;
  stats: SessionStats;
  redaction: RedactionInfo;
  has_handoff: boolean;
  event_count: number;
  resume_hint: string;
}

export interface BundleDetail {
  manifest: Manifest;
  handoff: Handoff | null;
  events: Event[];
  attachment_names: string[];
  resume_command_hint: string;
}

export interface HealthResponse {
  ok: boolean;
  bundle_count: number;
}
