variable "project_id" {
  description = "Google Cloud Platform Project ID"
  type        = string
  default     = "zerotrustdata"
}

variable "region" {
  description = "Google Cloud Platform Region"
  type        = string
  default     = "us-central1"
}

variable "zone" {
  description = "Google Cloud Platform Zone"
  type        = string
  default     = "us-central1-a"
}

variable "instance_name" {
  description = "Compute Engine instance name"
  type        = string
  default     = "ztd-gateway"
}

variable "machine_type" {
  description = "Compute Engine machine type (min 2 vCPU / 2-4 GB RAM per INV-DEPLOY-HOST-03 for idle/light hosting; e2-standard-4 recommended for concurrent evaluation waves)"
  type        = string
  default     = "e2-standard-4"
}

variable "boot_disk_size_gb" {
  description = "Boot disk size in GB"
  type        = number
  default     = 150
}

variable "boot_disk_type" {
  description = "Compute Engine boot disk type (pd-balanced recommended for SQLite WAL checkpoints and concurrent evaluation writes)"
  type        = string
  default     = "pd-balanced"
}

variable "public_hostname" {
  description = "Optional public DNS hostname for the Gateway HTTPS/mTLS endpoint (DNS-only / unproxied, e.g., gateway.example.com)"
  type        = string
  default     = ""
}

variable "gateway_posture" {
  description = "Gateway governance posture (doctrine, consensus, ratify, notary)"
  type        = string
  default     = "doctrine"
}

variable "enable_policy_guard" {
  description = "Enable the Gateway data-flow PolicyGuard engine (--policy-guard)"
  type        = bool
  default     = false
}

variable "policy_guard_profile" {
  description = "PolicyGuard built-in profile when enable_policy_guard is true (e.g., devops, strict)"
  type        = string
  default     = "devops"
}

variable "enable_public_spectator" {
  description = "Enable the anonymous Public Spectator mirror and Evaluation Explorer listener on loopback 127.0.0.1:8082 (for fronting via a TLS reverse proxy on 80/443)"
  type        = bool
  default     = false
}

