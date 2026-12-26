import type {
  CloseConnectionsRequest,
  CloseConnectionsResponse,
  DelayTestRequest,
  DelayTestResponse,
  RepairGlobalRulesRequest,
  RepairGlobalRulesResponse,
  RoutingResponse,
  RuleMatchResult,
  RuleStackResponse,
  RulesResponse,
  SetModeRequest,
  SetModeResponse,
  SwitchProxyRequest,
  SwitchProxyResponse,
  TimeWindow,
  UnpinProxyResponse,
  UpdateGlobalRulesRequest,
  UpdateGlobalRulesResponse,
  UpdateRuleTemplateRequest,
  UpdateRuleTemplateResponse,
} from '../types';
import { buildQuery, fetchJson } from './client';

export const controlApi = {
  /* Routing Flow */
  routing: (
    params: {
      group?: string;
      conn_id?: string;
      window?: TimeWindow;
      date?: string;
      history_cache?: 1;
    },
    signal?: AbortSignal,
  ) => fetchJson<RoutingResponse>(`/api/routing${buildQuery(params)}`, { signal }),

  /* Proxy Controls */
  switchProxy: (group: string, body: SwitchProxyRequest) =>
    fetchJson<SwitchProxyResponse>(`/api/proxies/${encodeURIComponent(group)}`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  unpinProxy: (group: string) =>
    fetchJson<UnpinProxyResponse>(`/api/proxies/${encodeURIComponent(group)}/fixed`, {
      method: 'DELETE',
    }),
  testDelay: (body: DelayTestRequest) =>
    fetchJson<DelayTestResponse>('/api/proxies/delay', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* Connection Controls */
  closeConnection: (id: string) =>
    fetchJson<{ ok?: boolean; id?: string }>(`/api/connections/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  closeConnections: (body: CloseConnectionsRequest) =>
    fetchJson<CloseConnectionsResponse>('/api/connections/close', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* Mode */
  setMode: (body: SetModeRequest) =>
    fetchJson<SetModeResponse>('/api/mode', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /* Rules & Simulator */
  rules: (params?: { group?: string; type?: string }, signal?: AbortSignal) =>
    fetchJson<RulesResponse>(`/api/rules${buildQuery(params ?? {})}`, { signal }),
  matchRule: (
    params: { target: string; port?: number | string; network?: string },
    signal?: AbortSignal,
  ) => fetchJson<RuleMatchResult>(`/api/rules/match${buildQuery(params)}`, { signal }),
  ruleStack: (signal?: AbortSignal) =>
    fetchJson<RuleStackResponse>('/api/rules/stack', { signal }),
  updateGlobalRules: (body: UpdateGlobalRulesRequest) =>
    fetchJson<UpdateGlobalRulesResponse>('/api/rules/global', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  repairGlobalRules: (body?: RepairGlobalRulesRequest) =>
    fetchJson<RepairGlobalRulesResponse>('/api/rules/global/repair', {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  updateRuleTemplate: (body: UpdateRuleTemplateRequest) =>
    fetchJson<UpdateRuleTemplateResponse>('/api/rules/template', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
};
