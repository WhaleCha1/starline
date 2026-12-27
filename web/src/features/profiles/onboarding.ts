import type { CoexistenceStatusResponse, KernelStatusResponse, ProfileActivateResult, SysProxyStatusResponse } from '../../types';

export function activationConfirmed(id: string, result: ProfileActivateResult) {
  return result.ok === true && result.profile_id === id && result.reloaded === true && !result.reload_error && !result.error;
}

export function checkedEnvironment(status: CoexistenceStatusResponse) {
  return typeof status.conflict_detected === 'boolean' && !status.checks_incomplete ? status : null;
}

export function kernelConnected(status: KernelStatusResponse, requestedPort?: number) {
  return status.state === 'running' && status.connected === true &&
    (requestedPort === undefined || status.mixed_port === requestedPort);
}

export function proxyConfirmed(status: SysProxyStatusResponse | null) {
  return status?.enabled === true && status.owned === true && Boolean(status.expected_server) &&
    status.server === status.expected_server;
}
