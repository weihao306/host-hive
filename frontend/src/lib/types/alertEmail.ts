export interface AlertEmailSettings {
  enabled: boolean;
  push_enabled: boolean;
  updated_at?: string;
}

export interface AlertEmail {
  id: string;
  name: string;
  enabled: boolean;
  smtp_host: string;
  smtp_port: number;
  security: string;
  username: string;
  has_password: boolean;
  from: string;
  to: string;
  created_at: string;
  updated_at: string;
}

export interface AlertEmailInput {
  name: string;
  enabled?: boolean;
  smtp_host: string;
  smtp_port: number;
  security: string;
  username: string;
  password: string;
  from: string;
  to: string;
}

export interface AlertEmailTestLog {
  id: string;
  config_name: string;
  success: boolean;
  message: string;
  created_at: string;
}

export interface AlertEmailTestStatus {
  status: string;
  message: string;
}
