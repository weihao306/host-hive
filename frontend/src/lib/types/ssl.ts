// 与 pkg/types/ssl.go 的 JSON 字段保持一致。

// 节点上的 acme.sh 环境状态，随节点心跳上报。
export interface AcmeStatus {
  installed: boolean;
  version?: string;
  home?: string;
  email?: string;
  ca?: string;
  ca_name?: string;
  cron: boolean;
}

// DNS 手动验证时待添加的 TXT 记录。
export interface SSLChallengeRecord {
  domain: string;
  value: string;
}

// 证书目录内一个文件的路径与大小，由节点解析上报。
export interface SSLCertFile {
  name: string;
  path: string;
  size: number;
}

// 一张证书在已部署网站上的部署状态：pending/applied。
export interface SSLDeployment {
  website_id: string;
  domain: string;
  target?: string;
  status: string;
  deployed_at?: string;
  error?: string;
}

// 一张 ACME 证书：status 为 issuing/active/failed/revoked；
// 有效/即将到期/已过期由前端按 not_after 推导。
export interface SSLCertificate {
  id: string;
  node_id: string;
  domain: string;
  alt_domains: string[];
  status: string;
  error?: string;
  key_type: string;
  ca?: string;
  issuer?: string;
  serial?: string;
  fingerprint?: string;
  public_key_algo?: string;
  not_before?: string;
  not_after?: string;
  cert_dir?: string;
  files?: SSLCertFile[];
  validation_mode: string;
  dns_provider?: string;
  dns_mode?: string;
  dns_credential_id?: string;
  challenge_alias?: string;
  webroot?: string;
  standalone_port?: number;
  auto_renew: boolean;
  renew_days?: number;
  challenge_records?: SSLChallengeRecord[];
  deployments: SSLDeployment[];
  deploy_website_ids?: string[];
  issued_at?: string;
  created_at: string;
  updated_at: string;
  expires_in_days: number;
  task_id?: string;
}

export interface SSLStats {
  total: number;
  valid: number;
  expiring: number;
  expired: number;
  issuing: number;
  failed: number;
}

// 证书列表页一次拉取的全部数据。
export interface SSLOverview {
  acme: AcmeStatus;
  certificates: SSLCertificate[];
  stats: SSLStats;
}

// 每个节点独立保存的 ACME 环境设置；EAB HMAC 不回传，has_eab 表示已保存。
export interface SSLSetting {
  node_id: string;
  email?: string;
  default_ca: string;
  default_key_type: string;
  eab_kid?: string;
  has_eab?: boolean;
  default_validation: string;
  default_http_mode?: string;
  dns_provider_id?: string;
  dns_credential_id?: string;
  auto_renew: boolean;
  renew_days: number;
  updated_at: string;
}

export interface SSLSettingInput {
  email: string;
  default_ca: string;
  default_key_type: string;
  eab_kid: string;
  // 留空表示沿用已保存的值。
  eab_hmac: string;
  default_validation: string;
  default_http_mode: string;
  dns_provider_id: string;
  dns_credential_id: string;
  auto_renew: boolean | null;
  renew_days: number;
}

export interface DNSProviderField {
  id: string;
  label: string;
  secret?: boolean;
}

// acme.sh 的 DNS 服务商插件及所需凭据字段。
export interface DNSProvider {
  id: string;
  name: string;
  fields: DNSProviderField[];
}

// DNS API 凭据的一个字段；Value 只在请求中出现，响应只有掩码值。
export interface SSLDNSCredentialEntry {
  field_id: string;
  label?: string;
  value: string;
}

export interface SSLDNSCredential {
  id: string;
  node_id: string;
  provider_id: string;
  provider_name?: string;
  name?: string;
  entries: SSLDNSCredentialEntry[];
  used_by: number;
  created_at: string;
  updated_at: string;
}

export interface SSLDNSCredentialInput {
  provider_id: string;
  name: string;
  // 更新时省略（null）表示保留原值。
  entries: SSLDNSCredentialEntry[] | null;
}

// 申请证书的请求体。
export interface SSLIssueInput {
  domain: string;
  alt_domains: string[];
  key_type: string;
  ca: string;
  // http-auto / webroot / standalone / dns。
  validation_mode: string;
  website_id: string;
  webroot: string;
  dns_provider: string;
  // auto / manual。
  dns_mode: string;
  credential_id: string;
  // 直接输入凭据（不保存为凭据记录）时使用。
  credential_values?: Record<string, string>;
  challenge_alias: string;
  auto_renew: boolean | null;
  renew_days: number;
  deploy_website_ids: string[];
  reissue: boolean;
}

export interface SSLAcmeInstallInput {
  install_path: string;
  email: string;
  ca: string;
  eab_kid: string;
  eab_hmac: string;
}

// 部署/取消部署证书到网站的请求体。
export interface SSLDeployInput {
  website_ids: string[];
}

export interface SSLPreflightInput {
  domain: string;
  validation_mode: string;
  website_id: string;
}

export interface SSLPreflightCheck {
  name: string;
  status: string;
  detail?: string;
}

export interface SSLPreflightResult {
  passed: boolean;
  checks: SSLPreflightCheck[];
}

// 202 受理响应的公共形态。
export interface SSLTaskResult {
  status: string;
  task_id: string;
}

export interface SSLIssueResult {
  certificate: SSLCertificate;
  task_id: string;
}

export interface SSLSettingsResult {
  setting: SSLSetting;
  task_id?: string;
}
