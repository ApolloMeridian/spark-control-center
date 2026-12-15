export type AuditQuery = {
  page: number;
  pageSize: number;
  q?: string;
  operation?: string;
  operator?: string;
  result?: string;
  tenant?: string;
  from?: string;
  to?: string;
};
export function auditParams(f: AuditQuery) {
  const params = new URLSearchParams();
  for (const [k, v] of Object.entries(f)) if (v) params.set(k, String(v));
  return params.toString();
}
