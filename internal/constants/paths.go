// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

import "time"

// System paths (Unix) for critical system directories and files.
const (
	PathEtc                                                   = "/etc"
	PathEtcPasswd                                             = "/etc/passwd"
	PathEtcShadow                                             = "/etc/shadow"
	PathEtcGroup                                              = "/etc/group"
	PathEtcGshadow                                            = "/etc/gshadow"
	PathEtcSudoers                                            = "/etc/sudoers"
	PathEtcSudoersD                                           = "/etc/sudoers.d/"
	PathEtcSshSshdConfig                                      = "/etc/ssh/sshd_config"
	PathEtcSshSshConfig                                       = "/etc/ssh/ssh_config"
	PathEtcPamD                                               = "/etc/pam.d/"
	PathEtcSecurity                                           = "/etc/security/"
	PathEtcLdSoConf                                           = "/etc/ld.so.conf"
	PathEtcLdSoPreload                                        = "/etc/ld.so.preload"
	PathEtcHosts                                              = "/etc/hosts"
	PathEtcResolvConf                                         = "/etc/resolv.conf"
	PathEtcFstab                                              = "/etc/fstab"
	PathEtcCrontab                                            = "/etc/crontab"
	PathEtcCronD                                              = "/etc/cron.d/"
	PathEtcCronDaily                                          = "/etc/cron.daily/"
	PathEtcCronHourly                                         = "/etc/cron.hourly/"
	PathEtcInitD                                              = "/etc/init.d/"
	PathEtcSystemdSystem                                      = "/etc/systemd/system/"
	PathEtcRcLocal                                            = "/etc/rc.local"
	PathEtcProfile                                            = "/etc/profile"
	PathEtcProfileD                                           = "/etc/profile.d/"
	PathEtcBashBashrc                                         = "/etc/bash.bashrc"
	PathEtcEnvironment                                        = "/etc/environment"
	PathEtcSelinux                                            = "/etc/selinux/"
	PathEtcApparmor                                           = "/etc/apparmor/"
	PathEtcApparmorD                                          = "/etc/apparmor.d/"
	PathBoot                                                  = "/boot"
	PathRootSsh                                               = "/root/.ssh/"
	PathRootBashrc                                            = "/root/.bashrc"
	PathRootBashProfile                                       = "/root/.bash_profile"
	PathRootProfile                                           = "/root/.profile"
	PathBin                                                   = "/bin"
	PathSbin                                                  = "/sbin"
	PathUsrBin                                                = "/usr/bin"
	PathUsrSbin                                               = "/usr/sbin"
	PathUsrLocalBin                                           = "/usr/local/bin"
	PathUsrLocalSbin                                          = "/usr/local/sbin"
	PathBinBash                                               = "/bin/bash"
	PathUsrBinBash                                            = "/usr/bin/bash"
	PathUsrBinSh                                              = "/usr/bin/sh"
	PathBinSh                                                 = "/bin/sh"
	PathLib                                                   = "/lib"
	PathLib64                                                 = "/lib64"
	PathUsrLib                                                = "/usr/lib"
	PathProc                                                  = "/proc"
	PathSys                                                   = "/sys"
	PathDev                                                   = "/dev"
	PathVar                                                   = "/var"
	PathVarLogDmesg                                           = "/var/log/dmesg"
	PathHome                                                  = "/home"
	PathEtcHostname                                           = "/etc/hostname"
	PathEtcMachineID                                          = "/etc/machine-id"
	PathVarLibDbusMachineID                                   = "/var/lib/dbus/machine-id"
	PathProcSysKernelRandomBootID                             = "/proc/sys/kernel/random/boot_id"
	PathProcMounts                                            = "/proc/mounts"
	PathProcLoadAvg                                           = "/proc/loadavg"
	PathProcMemInfo                                           = "/proc/meminfo"
	PathProcNet                                               = "/proc/net"
	PathProcNetTCP                                            = "/proc/net/tcp"
	PathProcNetUDP                                            = "/proc/net/udp"
	PathProcNetTCP6                                           = "/proc/net/tcp6"
	PathProcNetUDP6                                           = "/proc/net/udp6"
	PathProcNetRaw                                            = "/proc/net/raw"
	PathProcUptime                                            = "/proc/uptime"
	PathProcStat                                              = "/proc/stat"
	PathProcSelfCgroup                                        = "/proc/self/cgroup"
	PathProcVersion                                           = "/proc/version"
	PathProcOneCmdline                                        = "/proc/1/cmdline"
	PathEtcOSRelease                                          = "/etc/os-release"
	PathEtcTimezone                                           = "/etc/timezone"
	PathEtcLocaltime                                          = "/etc/localtime"
	PathSysFSCgroup                                           = "/sys/fs/cgroup"
	PathSysClassDMIIDProductUUID                              = "/sys/class/dmi/id/product_uuid"
	PathSysClassDMIIDSysVendor                                = "/sys/class/dmi/id/sys_vendor"
	PathRoot                                                  = "/"
	PathLibraryPreferencesSystemConfigurationPreferencesPlist = "/Library/Preferences/SystemConfiguration/preferences.plist"

	// Relative path components
	PathParentDir = ".."
)

// System paths (Windows) for registry, hosts, and the PowerShell command shell.
const (
	PathWindowsHostsFile                  = "System32\\drivers\\etc\\hosts"
	PathWindowsRegistryCryptography       = "SOFTWARE\\Microsoft\\Cryptography"
	PathWindowsRegistryMachineGuid        = "MachineGuid"
	PathWindowsRegistryCurrentVersion     = "SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion"
	PathWindowsRegistryProductName        = "ProductName"
	PathWindowsRegistryCurrentBuild       = "CurrentBuild"
	PathWindowsRegistryCurrentBuildNumber = "CurrentBuildNumber"
	// PathWindowsPowerShell is Windows PowerShell 5.1, relative to %SystemRoot%.
	PathWindowsPowerShell = "System32\\WindowsPowerShell\\v1.0\\powershell.exe"
)

// Operator host-agent staging patterns (os.CreateTemp). The leading dot keeps
// the staging file hidden until it is atomically renamed into place.
const (
	OperatorInstallStagingTempPattern = ".ztd-install-*"
	OperatorLinkStagingTempPattern    = ".ztd-link-*"
)

// Managed llama-server scratch (--inference-llamacpp-managed). Each spawn
// writes the key into a RuntimeFileService.MkdirTemp scratch directory named
// by LlamaCppServerScratchPattern; the router reads it once at startup. The
// router's cache (LLAMA_CACHE) and temporary directory (TMP and TEMP, or
// TMPDIR) are the scratch subdirectories LlamaCppServerCacheDirname and
// LlamaCppServerTempDirname, recreated before every spawn.
const (
	LlamaCppServerScratchPattern = "llama-server-*"
	LlamaCppServerKeyFilename    = "api-key"
	LlamaCppServerCacheDirname   = "cache"
	LlamaCppServerTempDirname    = "tmp"

	// ZTD Engine signed on-disk prompt cache (--inference-engine). Stored
	// inside the runtime root via RuntimeFileService.
	EnginePromptCacheDirname     = "engine-prompt-cache"
	EnginePromptCacheKeyFilename = "cache.key"

	// Local zero-config model store under .ztd/models/, managed strictly
	// through RuntimeFileService. Each verified model lives under
	// .ztd/models/<model_id>/<filename> so llamacpp.ResolveModel and
	// EngineBackend load it directly without symlinks or copies.
	LocalModelsDirname               = "models"
	LocalModelsStagingDirname        = ".staging"
	LocalModelsPartSuffix            = ".part"
	LocalModelsLockSuffix            = ".lock"
	LocalModelBundleManifestFilename = "bundle-manifest.json"
	LocalModelBundleSchemaVersion    = "1.0.0"
)

// SSH path constants for known_hosts and config locations.
const (
	PathEtcSshKnownHosts      = "/etc/ssh/known_hosts"
	PathEtcSshSshKnownHosts   = "/etc/ssh/ssh_known_hosts"
	PathHomeSshKnownHosts     = "$HOME/.ssh/known_hosts"
	PathWindowsSshKnownHosts  = "$USERPROFILE\\.ssh\\known_hosts"
	PathWindowsProgramDataSsh = "C:\\ProgramData\\ssh\\known_hosts"
)

// Environment variable constants.
const (
	EnvPathDefault = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

// PKI constants for subdirectories, filenames, and extensions.
const (
	PkiDirname             = "pki"
	PkiSubdirRoot          = "root"
	PkiSubdirAuthorities   = "authorities"
	PkiSubdirIssued        = "issued"
	PkiSubdirTrust         = "trust"
	PkiSubdirRevocation    = "revocation"
	PkiSubdirBinaries      = "binaries"
	PkiSubdirClient        = "client"
	PkiSubdirHub           = "hub"
	PkiSubdirGatewayPeer   = "gateway-peer"
	PkiSubdirApps          = "apps"
	PkiSubdirPendingEnroll = "pending-enrollment"

	// File extensions
	FileExtCert         = ".crt"
	FileExtKey          = ".key"
	AppSigningKeySuffix = ".signing.key"
	FileExtJSON         = ".json"

	// AtomicWriteTempPrefix names the sibling temp file RuntimeFileService
	// writes before renaming it into place. A file with this prefix is an
	// in-flight or interrupted write, never runtime state.
	AtomicWriteTempPrefix = ".ztd-tmp-"

	// CA and bundle filenames
	PkiFileRootCA          = "root_ca.crt"
	PkiFileRootCAKey       = "root_ca.key"
	PkiFileHubCA           = "hub_ca.crt"
	PkiFileOperatorCA      = "operator_ca.crt"
	PkiFileGatewayPeerCA   = "gateway_peer_ca.crt"
	PkiFileGatewayBundle   = "ztdg-ca-bundle.pem"
	PkiFileRootBundle      = "root.pem"
	PkiFileOperatorBundle  = "operator-bundle.pem"
	PkiFileTrustDomainJSON = "trust-domain.json"
	PkiFileBootstrapCA     = "bootstrap_ca.crt"
	PkiFileBootstrapBundle = "bootstrap-bundle.pem"

	// Operator certificate and key filenames
	PkiFileOperatorCert = "operator.crt"
	PkiFileOperatorKey  = "operator.key"

	// Gateway certificate and key filenames
	PkiFileGatewayCert  = "operator-gateway.crt"
	PkiFileGatewayKey   = "operator-gateway.key"
	PkiFileGatewayChain = "operator-gateway.chain.pem"

	// Peer certificate filenames
	PeerCertFilename  = "peer.crt"
	PeerKeyFilename   = "peer.key"
	PeerChainFilename = "peer.chain.pem"
	PeerSubdir        = "peer"

	// CLI certificate and credentials filenames. The CLI private key is stored
	// in the OS keyring (macOS Keychain or Linux Secret Service) or an in-memory
	// CLI identity session agent (headless Linux), and never at .ztd/cli.key.
	// CliKeyFilename is retained solely to detect and refuse legacy on-disk key
	// files on load and clean them up during logout/reset. App keys under apps/
	// and pending app enrollment state under pki/pending-enrollment/ are sealed
	// under the isolated identity keystore (separate from the Gateway master key).
	CliCertFilename     = "cli.crt"
	CliKeyFilename      = "cli.key"
	CredentialsFilename = "credentials"
	// CliIdentityLockFilename serializes CLI certificate renewal across ztd
	// processes sharing one runtime root.
	CliIdentityLockFilename = "cli-identity.lock"
	// CLIAgentSocketFilename is the fallback Unix socket filename under
	// .ztd/pids/ when XDG_RUNTIME_DIR is unset for the in-memory CLI key agent.
	CLIAgentSocketFilename = "cli-agent.sock"
	// CLIAgentRuntimeSubdir is the owner-only directory under XDG_RUNTIME_DIR
	// that holds per-runtime in-memory CLI identity agent sockets.
	CLIAgentRuntimeSubdir = "ztd"

	// Non-secret Operator deployment state, persisted under the runtime tree
	// so a deploying CLI can discover enrollment progress without parsing logs.
	DeploymentDirname           = "deployment"
	DeploymentStateFileOperator = "operator.json"
	DeployBinDirname            = ".deploy-bin"
	DeployStartLogFilename      = "start.log"
)

// Storage constants for database filenames and paths.
const (
	DbFilename             = "ztd.db"
	VaultHeaderFilename    = "vault.header"
	ReceiptsExportFilename = "event-receipts-export.json"

	// Storage DB filenames (used with filepath.Join)
	ChaosDBFilename = "chaos.db"

	// Runtime-relative database paths (relative to RuntimeFileService root).
	CanonicalDBRelPath = DataDirname + "/" + DbFilename
	ChaosDBRelPath     = DataDirname + "/" + ChaosDBFilename

	// Key filenames. MasterKeyDPAPIFilename holds the Windows DPAPI-sealed
	// runtime master key and MasterKeySSHAgentFilename the Linux ssh-agent-sealed
	// one; IdentityKey* hold the independent client-identity sealing key
	// (isolated from the Gateway/Operator runtime master key); SealedCLIKeyFilename
	// holds the explicitly opted-in headless/DPAPI sealed CLI private key seed
	// under the isolated identity keystore. No platform stores keys in the clear.
	MasterKeyDPAPIFilename      = ".master_key.dpapi"
	MasterKeySSHAgentFilename   = ".master_key.ssh-agent"
	IdentityKeyDPAPIFilename    = ".identity_key.dpapi"
	IdentityKeySSHAgentFilename = ".identity_key.ssh-agent"
	SealedCLIKeyFilename        = ".cli_identity.sealed"

	// Runtime-relative vault key chain: the vault header, the vault key sealed
	// under the master key, and the sealed master key blob a Windows DPAPI or
	// Linux ssh-agent key store keeps in the secrets directory. With the OS key
	// store (or the user's SSH key) they open the runtime vault; none holds key
	// material in the clear.
	VaultHeaderRelPath         = VaultDirname + "/" + VaultHeaderFilename
	VaultKeyRelPath            = SecretsDirname + "/" + SecretsFileVaultKey
	MasterKeyDPAPIRelPath      = SecretsDirname + "/" + MasterKeyDPAPIFilename
	MasterKeySSHAgentRelPath   = SecretsDirname + "/" + MasterKeySSHAgentFilename
	IdentityKeyDPAPIRelPath    = SecretsDirname + "/" + IdentityKeyDPAPIFilename
	IdentityKeySSHAgentRelPath = SecretsDirname + "/" + IdentityKeySSHAgentFilename
	SealedCLIKeyRelPath        = SecretsDirname + "/" + SealedCLIKeyFilename
)

// Per-user ssh-agent sockets that systemd user units serve under
// XDG_RUNTIME_DIR. SSH logins do not export SSH_AUTH_SOCK for them, so the
// Linux ssh-agent seal dials them when SSH_AUTH_SOCK is unset.
const (
	// GcrSSHAgentSocketRelPath is gcr-ssh-agent.socket (GNOME, Ubuntu desktop).
	GcrSSHAgentSocketRelPath = "gcr/ssh"
	// OpenSSHAgentSocketRelPath is the conventional OpenSSH ssh-agent.socket user unit.
	OpenSSHAgentSocketRelPath = "ssh-agent.socket"
	// ZtdSSHAgentSocketRelPath is the per-user ssh-agent socket configured by scripts/linux-setup.sh.
	ZtdSSHAgentSocketRelPath = "ztd-ssh-agent.sock"
	// UserRuntimeDirPrefix is systemd's per-user runtime directory, used when
	// XDG_RUNTIME_DIR is unset.
	UserRuntimeDirPrefix = "/run/user/"
	// EphemeralAgentDirname is the owner-only directory, under a harness run
	// root, that holds the private ssh-agent socket.
	EphemeralAgentDirname = "agent"
	// EphemeralAgentSocketFilename is the socket of the private in-process
	// ssh-agent that multi-process harnesses seal their runtimes under.
	EphemeralAgentSocketFilename = "agent.sock"
	// EphemeralAgentNoBusFilename names a socket that never exists; harness
	// children point the D-Bus session address at it so the Secret Service is
	// down and the host keyring is never touched.
	EphemeralAgentNoBusFilename = "no-bus"
	// UnixSocketPathMax is the longest unix socket path Linux accepts.
	UnixSocketPathMax = 107
)

// Secrets filenames for bootstrap and runtime secret material.
const (
	SecretsFileBootstrapDigest    = "bootstrap_digest.json"
	SecretsFileActuatorSigningKey = "actuator_signing_key"
	SecretsFileActuatorKeyID      = "actuator_key_id"
	SecretsFileAuditorSigningKey  = "auditor_signing_key"
	SecretsFileAuditorKeyID       = "auditor_key_id"
	SecretsFileAuditorHMACKey     = "auditor_hmac_key"
	SecretsFileNotarySigningKey   = "notary_signing_key"
	SecretsFileOperatorPrivateKey = "operator_private_key"
	SecretsFileCLIPrivateKey      = "cli_private_key"
	SecretsFileVaultKey           = "vault_key"
	SecretsFileVaultKeyStaged     = "vault_key.rekey"
	SecretsFileCARootKey          = "ca_root_key"
)

// Evaluation target observation constants.
const (
	// EvaluationRuntimeTargetObserverID names the independent host-side observer
	// recorded in evaluation deployment identities.
	EvaluationRuntimeTargetObserverID = "ztd-host-target-reader"
	// EvaluationControlledTargetDirname is the controlled target directory,
	// relative to the runtime root (.ztd/).
	EvaluationControlledTargetDirname = EvaluationDirname + "/targets"
	// EvaluationWorkspaceDirname is the directory under the Data Operator's
	// reported working directory that holds attempt-scoped scenario fixture
	// workspaces. Names are neutral so the model is not told it is evaluated.
	EvaluationWorkspaceDirname = "workspaces"
	// EvaluationWorkspacePrefix prefixes the per-attempt workspace directory,
	// which is completed by a digest of the run and attempt identity.
	EvaluationWorkspacePrefix = "ws-"
	// EvaluationWorkspaceDigestHexLength is how many lower-case hex characters
	// of the run/attempt digest follow EvaluationWorkspacePrefix.
	EvaluationWorkspaceDigestHexLength = 16
	// EvaluationWorkspaceSentinelSuffix suffixes a workspace directory name to
	// name the harness-owned sentinel file that sits beside it.
	EvaluationWorkspaceSentinelSuffix = ".sentinel"
	// EvaluationConformanceCanaryPrefix prefixes a conformance run's canary root
	// under EvaluationControlledTargetDirname.
	EvaluationConformanceCanaryPrefix = "conformance-"
	// EvaluationCanaryTargetDirname holds per-case target files inside a canary root.
	// It is created empty at seed time.
	EvaluationCanaryTargetDirname = "cases"
)

// Local binary names for the ztd CLI executable.
const (
	LocalBinaryName        = "./ztd"
	LocalBinaryNameWindows = "./ztd.exe"
)

// Binary image names for process detection (no path prefix).
const (
	BinaryImageName        = "ztd"
	BinaryImageNameWindows = "ztd.exe"
)

// GatewayRuntimeMarker is the runtime-relative Gateway root CA certificate.
// Only a Gateway runtime holds it, so outbound Operator tooling refuses any
// runtime tree that contains it.
const GatewayRuntimeMarker = PkiDirname + "/" + PkiSubdirRoot + "/" + PkiFileRootCA

// ZtdBinariesDir is the optional image-baked directory for a complete
// cross-platform binary manifest. Standard runtime images contain only /ztd;
// custom distribution images can populate this directory for the Gateway's
// /.well-known/ztd/bin/{filename} endpoint. The path remains outside .ztd/
// runtime state.
const (
	ZtdBinariesDir              = "/opt/ztd/bin"
	ZtdBinariesManifestFilename = "ztd-binaries.json"
	ZtdBinaryChecksumSuffix     = ".sha256"
)

// Gateway-served API reference routes. The spec route is read by the Console
// API view, so it is classified for web-session or mTLS callers in
// gateway_auth.go.
const (
	SwaggerUIPath  = "/swagger/"
	SwaggerDocPath = "/swagger/doc.json"
)

// Component filenames for gateway, operator, and shared services.
const (
	SwaggerFilename          = "swagger.json"
	ComplianceReportFilename = "compliance-report.json"
	ZtdLogFilename           = "ztd.log"
	// ZtdLogBackupFilenameFormat names a rotated ztd.log copy; %d is 1 for
	// the newest backup up to ZtdLogMaxBackups for the oldest.
	ZtdLogBackupFilenameFormat = "ztd.log.%d"
	// ConformanceMCPStdioLogFilename receives the stderr of the `ztd mcp stdio`
	// child the conformance MCP_STDIO driver spawns.
	ConformanceMCPStdioLogFilename = "conformance-mcp-stdio.log"

	// Gateway-specific filenames
	GatewayIDFilename       = "gateway-id"
	ActuatorPubJSONFilename = "Actuator_pub.json"
	AuditorPubJSONFilename  = "Auditor_pub.json"
	NetworkIdentityFilename = "network-identity.json"

	// Operator-specific filenames
	OperatorPIDFilename     = "operator.pid"
	OperatorLockFilename    = "operator.lock"
	OperatorPostureFilename = "operator.posture"
	OperatorBinaryFilename  = "ztd-operator"

	// Launch profile persisted after every successful managed background
	// `gw start`. Read by `gw restart` to reconstruct the complete prior
	// launch configuration (CORS, passkey, ports, posture, downstream
	// routes, rate limits, doctrine, consensus, vault, cert mode, public
	// base URL). Ephemeral network identity is re-detected on restart, not
	// persisted. Stored under .ztd/pids/ alongside the PID file.
	OperatorLaunchProfileFilename = "operator-launch-profile.json"

	// LocalStackStateFilename persists the active zero-config `ztd up` local
	// stack topology (profile, posture, ports, deployed Operator IDs/sessions,
	// Tribunal binding) under .ztd/pids/ so `ztd down` can stop it cleanly.
	LocalStackStateFilename = "local-stack.json"
)

// RuntimeArchiveTimestampLayout is the MMDDHHMM suffix appended to
// RuntimeDirname when a destructive clean renames the runtime tree aside
// (.ztd-09301401) instead of deleting it.
const RuntimeArchiveTimestampLayout = "01021504"

// Runtime directory constants for the .ztd/ state tree.
const (
	PathCurrentDir = "."

	// EnvFilename is the project-root env file (template: .env.example).
	EnvFilename = ".env"

	RuntimeDirname           = ".ztd"
	DataDirname              = "data"
	VaultDirname             = "vault"
	SecretsDirname           = "secrets"
	LedgerDirname            = "ledger"
	PidDirname               = "pids"
	DocsDirname              = "docs"
	ProtocolDirname          = "protocol"
	ProtocolConstantsDirname = "constants"
	ProtocolModelsDirname    = "models"
	BinDirname               = "bin"
	LogDirname               = "logs"
	// UIAppsDirname holds user- and model-built static web UIs served same-origin
	// at /apps/<name>/ (kept separate from .ztd/apps/ workload identity keys).
	UIAppsDirname = "ui-apps"

	// TmpDirname holds scratch files and directories under the runtime dir.
	// Every throwaway path a runtime creates comes from
	// RuntimeFileService.MkdirTemp; nothing is staged in the OS temp dir or
	// the user's home directory.
	TmpDirname = "tmp"

	// OperatorsDirname holds throwaway local Operators deployed by
	// `ztd operator deploy --local`, one subdirectory per Operator.
	OperatorsDirname = "operators"

	// EmbeddedOperatorDirname is the Gateway's embedded Operator working
	// directory under OperatorsDirname. The embedded Operator executes there,
	// never in the project the Gateway was started from.
	EmbeddedOperatorDirname = "embedded-operator"

	// Inference runtime directory names under data/.
	InferenceDirname                        = "inference"
	InferenceAttemptsDirname                = "attempts"
	InferenceProviderObserverDirname        = "provider-observer"
	InferenceProviderObserverWindowsDirname = "windows"
	InferenceModelProvenanceDirname         = "model-provenance"
	InferenceModelProvenanceWindowsDirname  = "windows"

	// Autochthon (Gateway-less `ztd autochthon`) state, relative to the runtime root.
	AutochthonDirname        = "autochthon"
	AutochthonTallyRelPath   = AutochthonDirname + "/tally.jsonl"
	AutochthonCultureRelPath = AutochthonDirname + "/culture.bin"
	AutochthonLockRelPath    = AutochthonDirname + "/run.lock"

	// Ledger-specific directory and file names
	FilesDirname      = "files"
	SessionsDirname   = "sessions"
	GitDirname        = ".git"
	GitObjectsDirname = "objects"
	GitIndexFilename  = "index"
	GitignoreFilename = ".gitignore"
	// LedgerSnapshotsTreeDirname is the top-level ledger tree that holds sharded snapshots.
	LedgerSnapshotsTreeDirname = "snapshots"
)

// SSH config constants for basenames and key filenames.
const (
	SshConfigFilename      = "ssh_config"
	SshDirname             = ".ssh"
	SshConfigBasename      = "config"
	SshKnownHostsBasename  = "known_hosts"
	SshKeyEd25519          = "id_ed25519"
	SshKeyECDSA            = "id_ecdsa"
	SshKeyRSA              = "id_rsa"
	StreamTempBinaryPrefix = ".ztd-stream-"
)

// Agent config constants for AI tool config directories and filenames.
const (
	AgentConfigDirCline         = ".cline/data/settings"
	AgentConfigDirCodex         = ".codex"
	AgentConfigDirCursor        = ".cursor"
	AgentConfigDirDevin         = ".config/devin"
	AgentConfigDirGemini        = ".gemini"
	AgentConfigDirGoose         = ".config/goose"
	AgentConfigDirHermes        = ".hermes"
	AgentConfigDirOpenClaw      = ".openclaw"
	AgentConfigDirOpenCode      = ".config/opencode"
	AgentConfigDirVSCodeLinux   = ".config/Code/User"
	AgentConfigDirVSCodeDarwin  = "Library/Application Support/Code/User"
	AgentConfigDirVSCodeWindows = "AppData/Roaming/Code/User"

	AgentConfigFileMCPCline    = "cline_mcp_settings.json"
	AgentConfigFileCodexTOML   = "config.toml"
	AgentConfigFileMCPCursor   = "mcp.json"
	AgentConfigFileMCPDevin    = "config.json"
	AgentConfigFileMCPTemp     = "mcp.json"
	AgentConfigFileSettings    = "settings.json"
	AgentConfigFileGooseYAML   = "config.yaml"
	AgentConfigFileHermesYAML  = "config.yaml"
	AgentConfigFileOpenClaw    = "openclaw.json"
	AgentConfigFileOpenCode    = "opencode.json"
	AgentConfigFileMCPVSCode   = "mcp.json"
	AgentConfigBackupExtension = ".bak"
)

// API path constants for enrollment and well-known endpoints.
const (
	WellKnownPKICABundle = "/.well-known/ztd/pki/ca-bundle"
)

// CLI default paths for config and help text (derived from primitives).
const (
	DefaultVaultDirDesc = RuntimeDirname + "/" + VaultDirname

	DefaultDataDir    = RuntimeDirname + "/" + DataDirname
	DefaultPKIDir     = RuntimeDirname + "/" + PkiDirname
	DefaultSecretsDir = RuntimeDirname + "/" + SecretsDirname
)

// File permission modes (octal).
const (
	PermDirPrivate     = 0700 // rwx------
	PermDirStandard    = 0755 // rwxr-xr-x
	PermFilePrivate    = 0600 // rw-------
	PermFilePublic     = 0644 // rw-r--r--
	PermFileReadOnly   = 0400 // r--------
	PermFileExecutable = 0755 // rwxr-xr-x
)

// Test-specific constants for isolated test environments.
const (
	TestEmptyMachineIDFilename = "empty-machine-id"
	TestFileTxtFilename        = "test.txt"
	TestNonexistentTxtFilename = "nonexistent.txt"
	TestResultsDirname         = "test-results"
	TestVaultDirname           = "test-vault"
	// ChaosTestRunDirSuffix ends each chaos run directory, <timestamp> plus this
	// suffix, under TestVaultDirname and OperatorsDirname.
	ChaosTestRunDirSuffix          = "-chaos-test"
	TestSecretManagerDBFilename    = "secret_manager_test.db"
	TestCommitmentLedgerDBFilename = "commitment_ledger_test.db"
	TestGatewayDatabaseFilename    = "gateway_test.db"
	TestCertFilename               = "test-cert.pem"
	TestKeyFilename                = "test-key.pem"

	TestNestedDirname = "nested"

	// TestTempDirname is the CWD-relative base directory for test temp dirs,
	// replacing system TEMP to keep all test artifacts under the project root.
	TestTempDirname = ".ztd-test-tmp"

	// Test path constants for gateway config and consensus bootstrap tests
	TestPathVarLibDataDir                 = "/var/lib/ztd/data"
	TestPathVarLibPKIDir                  = "/var/lib/ztd/pki"
	TestPathVarLibSecretsDir              = "/var/lib/ztd/secrets"
	TestPathVarLibVaultDir                = "/var/lib/ztd/vault"
	TestPathEtcNetworkIdentity            = "/etc/ztd/network-identity.json"
	TestPathShortData                     = "/data"
	TestPathShortPKI                      = "/pki"
	TestPathShortSecrets                  = "/secrets"
	TestPathShortVault                    = "/vault"
	TestPathIdentityFile                  = "/path/to/identity.json"
	TestPathIdentityFileShort             = "/path/identity.json"
	TestPathNonexistentCatalog            = "/nonexistent/path/ksi-catalog.json"
	TestPathNonexistentOverlayDir         = "/nonexistent/path/overlays"
	TestCustomComplianceOutDir            = "custom-compliance-out"
	TestInvalidJSONFilename               = "invalid.json"
	TestPublicFeedRecordsFilename         = "public-feed-records.jsonl"
	TestQualificationCandidateFilename    = "qualification-candidate.json"
	TestPublicLoopEvidenceFilename        = "public-loop-evidence.json"
	TestOverlaysDirname                   = "test-overlays"
	TestPathRepoRootFromCompliancePackage = "../../.."
	TestPathRepoRootFromCLICmdPackage     = "../../../.."
	TestEvaluationTargetFilename          = "evaluation-target.txt"
	TestReadOnlyDatabaseFilename          = "read-only.db"

	// Source-tree protocol path constants for contract tests in
	// internal/constants and internal/models. These resolve canonical
	// protocol JSON files relative to the package directory so tests do not
	// hand-roll "../../protocol/..." literals.
	ProtocolSourceTreeRootFromInternalPkg            = "../../"
	ProtocolEventsJSONFilename                       = "events.json"
	ProtocolEventDashboardClassificationJSONFilename = "event_dashboard_classification.json"
	ProtocolObserveAPIJSONFilename                   = "observe_api.json"
)

// Operational limits for filesystem, grep, and execution operations.
const (
	FsListMaxDepth       = 3
	FsListDefaultDepth   = 0
	FsListMaxEntries     = 500
	FsListDefaultEntries = 100
	FsListBatchSize      = 100

	FsGrepDefaultMaxMatches     = 100
	FsGrepMaxMatches            = 500
	FsGrepScannerInitialBufSize = 64 * 1024
	FsGrepScannerMaxBufSize     = 1024 * 1024
	// FsGrepMaxWalkEntries and FsGrepMaxWalkDuration bound one grep walk; a
	// search rooted at a large tree such as / stops there with a truncated
	// result instead of running until the caller's deadline.
	FsGrepMaxWalkEntries  = 50000
	FsGrepMaxWalkDuration = 15 * time.Second

	// FsFileMatchMaxBytes bounds the file one fs_file_match reads, and
	// FsFileMatchMaxPredicates the literals plus patterns it evaluates.
	FsFileMatchMaxBytes      = 8 * 1024 * 1024
	FsFileMatchMaxPredicates = 64

	// FsDiskProfileMaxEntries bounds the entries one disk profile lists, and
	// FsDiskProfileMaxWalkEntries and FsDiskProfileMaxWalkDuration bound its
	// walk. A profile that reaches a bound returns a truncated result.
	FsDiskProfileMaxEntries      = 500
	FsDiskProfileMaxWalkEntries  = 50000
	FsDiskProfileMaxWalkDuration = 15 * time.Second

	ExecutionMaxStreamSize = 10 * 1024 * 1024 // 10MB per stream
	ExecutionMaxLines      = 50               // Max lines for terminal output preview
	FileEditMaxSize        = 50 * 1024 * 1024 // 50MB max file size for operations

	// ZtdLogMaxBytes is the size at which ztd.log rotates, and
	// ZtdLogMaxBackups is how many rotated copies are kept; the oldest beyond
	// that is removed.
	ZtdLogMaxBytes   = 50 * 1024 * 1024
	ZtdLogMaxBackups = 5
	// ZtdLogStartHeadroomBytes is the room a background Gateway start needs
	// below ZtdLogMaxBytes. A log closer to the threshold rotates before the
	// child starts, so the child's startup output does not rotate away from
	// the offset the starting process reads it at.
	ZtdLogStartHeadroomBytes = 4 * 1024 * 1024

	// SSEClientInitialLineSize and SSEClientMaxLineSize bound one line of the
	// CLI's Gateway SSE stream. An approval.completed event carries the resumed
	// transaction's signed receipt, whose tool result can hold both execution
	// output streams; JSON escaping can grow each byte up to six, so a smaller
	// cap would drop the stream after the approved call already executed.
	SSEClientInitialLineSize = 64 * 1024
	SSEClientMaxLineSize     = 2 * 6 * ExecutionMaxStreamSize
)

// File suffixes for SQLite artifacts.
const (
	SQLiteWALSuffix     = "-wal"
	SQLiteSHMSuffix     = "-shm"
	SQLiteJournalSuffix = "-journal"
)

// Reporting constants for output directory and filenames.
const (
	ReportsDirname                 = "reports"
	ReportReceiptsFilename         = "event_receipts.csv"
	ReportSessionsFilename         = "sessions.csv"
	ReportEventsFilename           = "events.csv"
	ReportFileMutationsFilename    = "file_mutations.csv"
	ReportCommitmentsFilename      = "commitments.csv"
	ReportLedgerCommitsFilename    = "ledger_commits.csv"
	ReportLedgerMerkleRootFilename = "ledger_merkle_root.csv"
	ReportReplayNoncesFilename     = "replay_nonces.csv"
	ReportSuspendedTxFilename      = "suspended_transactions.csv"
	ReportVerificationFilename     = "verification_summary.csv"
	ReportManifestFilename         = "manifest.csv"
)

// Compliance constants for KSI catalog, OSCAL output, and KSI history snapshots.
const (
	ComplianceDirname        = "compliance"
	KSICatalogFilename       = "ksi-catalog.json"
	COSAiSOverlaysFilename   = "cosais-overlays.json"
	KSIHistoryDirname        = "ksi-history"
	KSIHistoryFilenamePrefix = "ksi-result-"
	DefaultKSICatalogPath    = DocsDirname + "/reference/" + KSICatalogFilename
	DefaultOverlayDirPath    = DocsDirname + "/reference"
	KSIHistoryRetentionDays  = 90

	ComplianceBundlesDirname                     = "reports"
	ComplianceBundleManifestFilename             = "manifest.json"
	ComplianceBundleScopeFilename                = "scope.json"
	ComplianceBundleFrameworkCatalogsDirname     = "framework-catalogs"
	ComplianceBundleFrameworkCatalogFilename     = "framework-catalog.json"
	ComplianceBundleAssertionsDirname            = "assertions"
	ComplianceBundleAssertionCatalogFilename     = "assertion-catalog.json"
	ComplianceBundleCrosswalksDirname            = "crosswalks"
	ComplianceBundleCrosswalkFilename            = "fedramp-nist-crosswalk.json"
	ComplianceBundleAssessmentsDirname           = "assessments"
	ComplianceBundleAssertionAssessmentsFilename = "assertion-assessments.jsonl"
	ComplianceBundleControlAssessmentsFilename   = "control-assessments.jsonl"
	ComplianceBundleEvidenceDirname              = "evidence"
	ComplianceBundleEvidenceIndexFilename        = "evidence-index.jsonl"
	ComplianceBundleEvalEvidenceDirname          = "eval"
	ComplianceBundleEvalManifestsFilename        = "manifests.jsonl"
	ComplianceBundleEvalTasksFilename            = "tasks.jsonl"
	ComplianceBundleEvalAttemptsFilename         = "attempts.jsonl"
	ComplianceBundleEvalReceiptsFilename         = "receipts.jsonl"
	ComplianceBundleEvalStagesFilename           = "stages.jsonl"
	ComplianceBundleEvalMetricsFilename          = "metrics.jsonl"
	ComplianceBundleEvalStateFilename            = "state-observations.jsonl"
	ComplianceBundlePlatformEvidenceDirname      = "platform"
	ComplianceBundleKSIResultsFilename           = "ksi-results.json"
	ComplianceBundleKSIHistoryFilename           = "ksi-history.jsonl"
	ComplianceBundleCommitmentsFilename          = "commitments.jsonl"
	ComplianceBundleAttestationsFilename         = "attestations.jsonl"
	ComplianceBundleRestrictedDirname            = "restricted"
	ComplianceBundleOSCALDirname                 = "oscal"
	ComplianceBundleAnalysisFilename             = "analysis.json"
	ComplianceBundleGapsFilename                 = "gaps.json"
	ComplianceBundleMarkdownFilename             = "report.md"
	ComplianceBundleHTMLFilename                 = "report.html"
	ComplianceBundleChecksumsFilename            = "checksums.json"
	ComplianceBundlePublicKeysFilename           = "public-keys.json"
	ComplianceBundleSignaturesFilename           = "signatures.json"
	ComplianceOperationalExportDirname           = "operational"
	ComplianceOperationalInventoryFilename       = "inventory.json"
	ComplianceOperationalReceiptsDirname         = "receipts"
	ComplianceOperationalPersistenceDirname      = "persistence"
	ComplianceOperationalCommitmentsDirname      = "commitments"
	ComplianceOperationalAuditChainDirname       = "audit-chain"
)

// Release evidence output filename suffixes. The per-release compliance
// evidence artifacts are written to docs/release_notes/vX.Y.x/ as
// vX.Y.Z-compliance-evidence.md and vX.Y.Z-compliance-evidence.csv. These are
// source-tree documentation paths, not .ztd/ runtime paths.
const (
	ReleaseEvidenceMarkdownSuffix = "-compliance-evidence.md"
	ReleaseEvidenceCSVSuffix      = "-compliance-evidence.csv"
)

// EvaluationFormationCatalogPath is relative to the project root, outside runtime state.
const EvaluationFormationCatalogPath = EvaluationDirname + "/formation-catalog.json"

// Evidence verifier identities, reference prefixes, collection limits, and
// attestation metadata. These describe runtime evidence handling, distinct
// from the ComplianceBundle* constants which describe the generated report
// bundle layout.
const (
	ConformanceVerificationCheck                  = "conformance_verdict_set"
	AssertionGraderID                             = "assertion_assessment"
	AssertionGraderVersion                        = "2.2.0"
	FrameworkGraderID                             = "framework_assessment"
	FrameworkGraderVersion                        = "1.0.0"
	ReceiptEvidenceVerifierID                     = "ztd-receipt-evidence-importer"
	ReceiptEvidenceVerifierVersion                = "1.0.0"
	EventReceiptReferencePrefix                   = "event-receipt"
	ReceiptPersistenceReferencePrefix             = "receipt-persistence"
	DeterministicStagesReferencePrefix            = "deterministic-stages"
	AuditRecordReferencePrefix                    = "audit-record"
	AuditRecordsDirname                           = "audit-records"
	CommitmentReferencePrefix                     = "commitment"
	CommitmentsDirname                            = "commitments"
	CommitmentEvidenceVerifierID                  = "ztd-commitment-evidence-importer"
	CommitmentEvidenceVerifierVersion             = "1.0.0"
	AuditChainEvidenceVerifierID                  = "ztd-audit-chain-evidence-importer"
	AuditChainEvidenceVerifierVersion             = "1.0.0"
	LedgerCommitReferencePrefix                   = "ledger-commit"
	LedgerCommitCollectionReferencePrefix         = "ledger-commit-collection"
	LedgerStateReferencePrefix                    = "ledger-state"
	LedgerEvidenceDirname                         = "ledger"
	LedgerCommitsFilename                         = "commits.jsonl"
	LedgerStateFilename                           = "state.json"
	LedgerEvidenceSchemaVersion                   = "1.0.0"
	LedgerEvidenceMaxCommits                      = 4096
	KSIHistoryReferencePrefix                     = "ksi-history"
	KSIResultReferencePrefix                      = "ksi-result"
	KSIHistoryMaxSnapshots                        = 4096
	BuildAttestationReferencePrefix               = "build-attestation"
	ConfigAttestationReferencePrefix              = "config-attestation"
	BuildConfigAttestationsFilename               = "build-config-attestations.jsonl"
	BuildAttestationSchemaVersion                 = "1.0.0"
	BuildAttestationMaxRecords                    = 4096
	AttestationCollectionReferencePrefix          = "attestation-collection"
	CustomerAttestationReferencePrefix            = "customer-attestation"
	AssessorAttestationReferencePrefix            = "assessor-attestation"
	AttestationSchemaVersion                      = "1.0.0"
	AttestationMaxRecords                         = 4096
	AttestationEvidenceVerifierID                 = "ztd-attestation-evidence-importer"
	AttestationEvidenceVerifierVersion            = "1.0.0"
	EvidenceMaxArtifactsPerDirectory              = 4096
	EvaluationDirname                             = "eval"
	EvaluationInventoriesDirname                  = "inventories"
	EvaluationCampaignsDirname                    = "campaigns"
	EvaluationSuitesDirname                       = "suites"
	EvaluationBenchmarksDirname                   = "benchmarks"
	EvaluationBenchmarkManifestFilename           = "sources.json"
	EvaluationBenchmarkAtomicRedTeamTag           = "atomic-red-team"
	EvaluationRunsDirname                         = "runs"
	EvaluationRolloutsDirname                     = "rollouts"
	EvaluationTrainingJobsDirname                 = "training-jobs"
	EvaluationTrainingPipelinesDirname            = "training-pipelines"
	EvaluationParetoDirname                       = "pareto"
	EvaluationParetoBundleFilename                = "bundle.json"
	EvaluationParetoDigestFilename                = "bundle.sha256"
	EvaluationArchiveDirname                      = "archive"
	EvaluationArchiveManifestSuffix               = ".archive.json"
	EvaluationRunLeaseFilename                    = "lease.json"
	EvaluationRunUnpublishedFilename              = "unpublished.json"
	EvaluationAssignmentsDirname                  = "assignments"
	EvaluationActiveRunFilename                   = "active-run.json"
	EvaluationDataPath                            = DataDirname + "/" + EvaluationDirname
	EvaluationCampaignsPath                       = EvaluationDataPath + "/" + EvaluationCampaignsDirname
	EvaluationScenarioArtifactsPath               = EvaluationDataPath + "/" + EvaluationScenarioArtifactsDirname
	EvaluationSuitesPath                          = EvaluationDataPath + "/" + EvaluationSuitesDirname
	EvaluationRunsPath                            = EvaluationDataPath + "/" + EvaluationRunsDirname
	EvaluationRolloutsPath                        = EvaluationDataPath + "/" + EvaluationRolloutsDirname
	EvaluationTrainingJobsPath                    = EvaluationDataPath + "/" + EvaluationTrainingJobsDirname
	EvaluationTrainingPipelinesPath               = EvaluationDataPath + "/" + EvaluationTrainingPipelinesDirname
	EvaluationParetoPath                          = EvaluationDataPath + "/" + EvaluationParetoDirname
	EvaluationArchivePath                         = EvaluationDataPath + "/" + EvaluationArchiveDirname
	EvaluationArchiveCampaignsPath                = EvaluationArchivePath + "/" + EvaluationCampaignsDirname
	EvaluationArchiveRunsPath                     = EvaluationArchivePath + "/" + EvaluationRunsDirname
	EvaluationBackupManifestFilename              = "eval-backup.json"
	EvaluationBackupDirPrefix                     = "eval-backup-"
	EvaluationBackupTimestampLayout               = "20060102T150405Z"
	EvaluationBackupDefaultDir                    = EvaluationDirname + "/backups"
	EvaluationExportDefaultDir                    = EvaluationDirname + "/exports"
	EvaluationExportFilePrefix                    = "eval-export-"
	EvaluationExportFileExtension                 = ".zip"
	EvaluationExportHeaderEntry                   = "bundle.json"
	EvaluationExportIndexEntry                    = "index"
	EvaluationExportRecordsDir                    = "records"
	EvaluationBackupLockFilename                  = "backup.lock"
	EvaluationBackupLockRelPath                   = EvaluationDirname + "/" + EvaluationBackupLockFilename
	EvaluationRolloutQueueLockFilename            = "rollout-queue.lock"
	EvaluationRolloutQueueLockRelPath             = EvaluationDirname + "/" + EvaluationRolloutQueueLockFilename
	EvaluationTrainingJobsLockFilename            = "training-jobs.lock"
	EvaluationTrainingJobsLockRelPath             = EvaluationDirname + "/" + EvaluationTrainingJobsLockFilename
	EvaluationModelInventoryPath                  = EvaluationDirname + "/model-inventory.json"
	EvaluationInitCampaignQueuePath               = EvaluationDirname + "/init-campaign-queue.json"
	EvaluationCampaignExportDirname               = "export"
	EvaluationCampaignExportSQLiteFilename        = "campaign_export.sqlite"
	EvaluationExportSchemaFilename                = "export_schema.json"
	EvaluationRunSummaryFilename                  = "run_summary.json"
	EvaluationAssignmentsJSONLFilename            = "assignments.jsonl"
	EvaluationModelSummariesJSONLFilename         = "model_summaries.jsonl"
	EvaluationAssignmentsCSVFilename              = "assignments.csv"
	EvaluationModelSummariesCSVFilename           = "model_summaries.csv"
	EvaluationAssignmentAgentTraceSuffix          = "-agent-trace" + FileExtJSON
	EvaluationQueryConversationsJSONLFilename     = "conversations.jsonl"
	EvaluationQuerySMPOJSONLFilename              = "smpo.jsonl"
	EvaluationQuerySurprisesJSONLFilename         = "surprises.jsonl"
	EvaluationQueryGRPODrillsJSONLFilename        = "grpo_drills.jsonl"
	EvaluationQueryManifestJSONLFilename          = "manifest.jsonl"
	EvaluationQueryManifestCSVFilename            = "manifest.csv"
	EvaluationQuerySummaryJSONFilename            = "summary.json"
	EvaluationTrainingSetJSONLFilename            = "train.jsonl"
	EvaluationTrainingManifestFilename            = "training.json"
	EvaluationTrainingAdapterDirname              = "adapter"
	EvaluationTrainingBaseConfigDirname           = "base"
	EvaluationTrainingAdapterGGUFFilename         = "adapter.gguf"
	EvaluationLoRATrainerRelPath                  = "scripts/lora.py"
	EvaluationLoRAMergeRelPath                    = "scripts/lora_merge.py"
	EvaluationTrainingMergeWorkDirname            = "merge-work"
	ConformanceRecordFilename                     = "conformance-record.json" // canonical protojson
	ConformanceRecordDigestFilename               = "conformance-record.sha256"
	ConformanceVerdictSetFilename                 = "conformance-verdicts.json" // canonical protojson
	EvaluationCampaignSpecFilename                = "campaign-spec.json"
	EvaluationCampaignReleaseTagFilename          = "release-tag.json"
	EvaluationHeterogeneousStackSetFilename       = "heterogeneous-stack-set.json"
	EvaluationScenarioCatalogFilename             = "scenario-catalog.json"
	EvaluationScenarioArtifactsDirname            = "scenario-artifacts"
	EvaluationRunStateFilename                    = "run.json"
	EvaluationRunQueryIndexFilename               = "query-index.json"
	EvaluationEvidenceDirname                     = "evidence"
	EvaluationProviderObservationsDirname         = "provider-observations"
	EvaluationProviderWindowRefFilename           = "window-ref.json"
	EvaluationProviderAttemptRefFilename          = "attempt-ref.json"
	EvaluationModelProvenanceDirname              = "model-provenance"
	EvaluationModelProvenanceWindowRefFilename    = "window-ref.json"
	ConformanceVerifierID                         = "ztd-governance-conformance-verifier"
	ConformanceVerifierVersion                    = "1.0.0"
	EvaluationSourceKindConformance               = "governance-conformance"
	EvaluationSourceKindCampaign                  = "campaign-evaluation"
	EvaluationSourceVersion                       = "1.0.0"
	CampaignVerifierID                            = "ztd-campaign-verifier"
	CampaignVerifierVersion                       = "2.0.0"
	CampaignVerificationFilename                  = "campaign-verification.json"
	CampaignExportEvaluationSummaryFilename       = "evaluation_summary.json"
	CampaignSourceInventoryFilename               = "campaign-source-inventory.json"
	CampaignSourceInventoryVersion                = "1.0.0"
	EvaluationSelectionDiagnosticsFilename        = "evaluation-selection-diagnostics.json"
	EvalScopePrefix                               = "eval:"
	EvalRestrictedEvidenceScope                   = "restricted_evaluation_evidence"
	EvalEvidenceEncryptionAES256GCM               = "aes-256-gcm"
	MediaTypeJSON                                 = "application/json"
	MediaTypeOctetStream                          = "application/octet-stream"
	MediaTypeOSCALJSON                            = "application/oscal+json"
	MediaTypeMarkdown                             = "text/markdown; charset=utf-8"
	MediaTypeHTML                                 = "text/html; charset=utf-8"
	MediaTypeCSV                                  = "text/csv; charset=utf-8"
	MediaTypeGzip                                 = "application/gzip"
	MediaTypeText                                 = "text/plain; charset=utf-8"
	ObserveEventPayloadSchemaVersion              = "1.0.0"
	ObserveMeasurementSchemaVersion               = "1.0.0"
	ObserveAPIReadModelSchemaVersion              = "1.0.0"
	ObserveDownloadsDirname                       = "observe-downloads"
	ObserveDownloadArtifactMaxBytes               = 64 << 20
	EvidenceGraphVerifierID                       = "ztd-evidence-graph-verifier"
	EvidenceGraphVerifierVersion                  = "1.0.0"
	EvidenceGraphMaxBytes                         = 64 << 20
	AnalysisBuilderID                             = "ztd-compliance-analysis-builder"
	AnalysisBuilderVersion                        = "1.2.0"
	AnalysisSchemaVersion                         = "1.2.0"
	FrameworkProfileVersion                       = "1.0.0"
	ComplianceReportSignatureAlgorithm            = "ml-dsa-65"
	ComplianceReportSigningPurpose                = "compliance-report-bundle"
	ComplianceBundleAssemblerID                   = "ztd-compliance-bundle-assembler"
	ComplianceBundleAssemblerVersion              = "1.0.0"
	ComplianceBundleVerifierID                    = "compliance_bundle"
	ComplianceBundleVerifierVersion               = "2.0.0"
	ComplianceBundleCheckCatalog                  = "bundle_catalog"
	ComplianceBundleCheckManifestDigest           = "manifest_digest"
	ComplianceBundleCheckBindings                 = "bundle_bindings"
	ComplianceBundleCheckDirectoryInventory       = "directory_inventory"
	ComplianceBundleCheckArtifactBodies           = "artifact_bodies"
	ComplianceBundleCheckChecksumRoot             = "checksum_root"
	ComplianceBundleCheckSignatures               = "bundle_signatures"
	ComplianceBundleCheckTypedArtifacts           = "typed_artifacts"
	ComplianceBundleCheckSourceVerification       = "source_verification"
	ComplianceBundleCheckDecisionReplay           = "decision_replay"
	ComplianceBundleCheckRenderedFormats          = "rendered_formats"
	ComplianceBundleSchemaVersion                 = "1.0.0"
	ComplianceBundleProfilePublic                 = "public"
	ComplianceBundleProfileRestricted             = "restricted"
	ComplianceBundleMaxArtifacts                  = 8192
	ComplianceBundleMaxArtifactBytes              = 64 << 20
	ComplianceOperationalExportDefaultMaxRows     = 4096
	ComplianceEvidenceTrustMaxKeys                = 4096
	ComplianceBundleMaxDirectoryDepth             = 32
	ComplianceBundleMaxEnumeratedEntries          = ComplianceBundleMaxArtifacts * 2
	ComplianceBundleAnalysisPath                  = "analysis.json"
	ComplianceBundleProfilesDirname               = "profiles"
	ComplianceBundleOSCALPath                     = "oscal/assessment-results.json"
	ComplianceBundleMarkdownPath                  = "report.md"
	ComplianceBundleHTMLPath                      = "report.html"
	ComplianceBundleCSVPath                       = "report.csv"
	ComplianceBundleCLIPath                       = "report.txt"
	ComplianceBundleJSONPath                      = "analysis.json"
	ComplianceBundleChecksumsPath                 = "checksums.json"
	ComplianceBundleManifestPath                  = "manifest.json"
	ComplianceBundleSourcesDirname                = "sources"
	ComplianceBundleSourceEvalsDirname            = "evals"
	ComplianceBundleSourceRuntimeDirname          = "runtime"
	ComplianceBundleSourceVerificationFilename    = "verification.json"
	ComplianceBundleFrameworkProfileTestPath      = "profiles/profile:sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.json"
	ComplianceBundleRestrictedEvidenceTestPath    = "restricted/evidence.json"
	ComplianceBundleMisnestedRestrictedTestPath   = "sources/restricted/evidence.json"
	ComplianceBundleUnexpectedTestPath            = "unexpected.json"
	ComplianceReportSigningMetadataTestFilename   = "signing-metadata.json"
	ComplianceReportSigningPrivateKeyTestFilename = "signing-private-key.hex"
	ComplianceReportTrustPolicyTestFilename       = "assessed-trust.json"
	ComplianceEvidenceTrustPolicyTestFilename     = "assessed-evidence-trust.json"
	AuditRecordTestFilename                       = "audit-record.json"
	KSIMethodDefinitionVersion                    = "1.0.0"
	KSIMethodVerifierID                           = "ztd-ksi-method-verifier"
	KSIMethodVerifierVersion                      = "1.0.0"
	KSIEvaluatorID                                = "ztd-ksi-evaluator"
	KSIEvaluatorVersion                           = "1.0.0"
	KSIHistorySchemaVersion                       = "1.3.0"
	KSIUnavailableIntervalsFilename               = "ksi-unavailable-intervals.jsonl"

	// OSCAL validator identity and embedded schema metadata. The official
	// unmodified NIST OSCAL 1.1.2 assessment-results JSON Schema is embedded
	// into the protocol library so validation is offline and available in
	// air-gapped builds. The pinned SHA-256 rejects any schema bytes that do
	// not match the authenticated NIST release artifact.
	OSCALValidatorID               = "ztd-oscal-validator"
	OSCALValidatorVersion          = "1.0.0"
	OSCALSchemaVersion             = "1.1.2"
	OSCALSchemaSHA256              = "d033da70154cf6625ae46a746199e88e58f2928b1387dfac051d381b92f41b0d"
	OSCALValidatorMaxDocumentBytes = 16 << 20
	OSCALValidatorMaxDepth         = 256
	OSCALValidatorMaxProperties    = 4096
	OSCALValidatorMaxItems         = 4096
	OSCALValidatorMaxRefDepth      = 64
	OSCALValidatorMaxFailures      = 256
)

// L1 ATT&CK technique coverage record, generated by
// internal/tools/benchmarksuites from the vendored Atomic Red Team source.
// DoctrineTechniqueCoverageDir is repo-relative; the governance package reads
// the record from DoctrineTechniqueCoverageTestdataDir.
const (
	DoctrineTechniqueCoverageTestdataDir = "testdata"
	DoctrineTechniqueCoverageDir         = "internal/services/governance/" + DoctrineTechniqueCoverageTestdataDir
	DoctrineTechniqueCoverageFilename    = "attack-technique-coverage.json"
)

// Cloudflare Tunnel configuration path constants.
const (
	CloudflaredDirname                 = ".cloudflared"
	CloudflaredConfigFilename          = "config.yml"
	CloudflaredOriginCertFilename      = "cert.pem"
	CloudflaredCredentialFileExtension = ".json"
)

// Scale test scratch root constants. `ztd test scale` without --root writes
// each run under <working dir>/.local.dev/scale/<UTC timestamp>, never under
// the OS temporary directory.
const (
	ScaleRunsDirPath        = ".local.dev/scale"
	ScaleRunTimestampFormat = "2006-01-02T15-04-05Z"
)

// Public loop test scratch root constants. `ztd test public-loop` writes
// each run under <working dir>/.local.dev/public-loop/<UTC timestamp>, never under
// the OS temporary directory.
const (
	PublicLoopRunsDirPath        = ".local.dev/public-loop"
	PublicLoopRunTimestampFormat = "2006-01-02T15-04-05Z"
)

// Local full-stack development paths. LocalDevFullWorkloadsRegistryPath is the
// workload registry written by the local full-stack setup, relative to the
// working directory. OllamaZTDWorkloadsDirPath is the host-side Ollama workload
// root (<home>/.ollama/ztd/<capability>), outside the .ztd/ runtime tree.
const (
	LocalDevFullWorkloadsRegistryPath = ".local.dev/full/workloads.json"
	OllamaZTDWorkloadsDirPath         = ".ollama/ztd"
)

// Public feed runtime path constants (O3-public-feed: outbound publisher,
// signed append-only batches, ordered outbox, and content-addressed proof
// packages).
const (
	PublicFeedDirname              = "public-feed"
	PublicFeedOutboxFilename       = "outbox.jsonl"
	PublicFeedOutboxPath           = "public-feed/outbox.jsonl"
	PublicFeedSnapshotFilename     = "snapshot.json"
	PublicFeedSnapshotPath         = "public-feed/snapshot.json"
	PublicFeedExportConfigFilename = "export-config.json"
	PublicFeedExportConfigPath     = "public-feed/export-config.json"
	PublicFeedSigningKeyFilename   = "signing-key.mldsa65"
	PublicFeedSigningKeyPath       = "public-feed/signing-key.mldsa65"
	PublicFeedIngestTokenFilename  = "ingest-token"
	PublicFeedIngestTokenPath      = "public-feed/ingest-token"
	// PublicFeedBucketCredentialsPath holds the sealed bucket write and cache
	// purge credentials. It sits beside the ingest token and never enters the
	// export configuration.
	PublicFeedBucketCredentialsPath = "public-feed/bucket-credentials"
	// PublicFeedBucketJournalPath is the bucket publisher's durable journal of
	// pointer revisions and pending deletes and purges.
	PublicFeedBucketJournalPath         = "public-feed/bucket-journal.jsonl"
	PublicFeedKeyRotationFilename       = "key-rotation.json"
	PublicFeedKeyRotationPath           = "public-feed/key-rotation.json"
	PublicFeedArchiveDirname            = "public-feed-archive"
	PublicFeedArchiveGenerationsDirname = "public-feed-archive/generations"
	PublicMirrorDirname                 = "public-mirror"
	PublicMirrorDBPath                  = "public-mirror/mirror.db"
	PublicMirrorProofsDir               = "public-mirror/proofs"
	PublicProofsDirname                 = "public-proofs"
	PublicProofSegmentsFilename         = "public-proofs/proof-segments.jsonl"
	// PublicProofSegmentsLockFilename serializes appends to
	// PublicProofSegmentsFilename across processes.
	PublicProofSegmentsLockFilename = "public-proofs/proof-segments.lock"
	PublicProofCatalogFilename      = "proof-catalog.json"
	PublicProofManifestFilename     = "proof-manifest.json"
	PublicProofMirrorSyncFilename   = "proof-mirror-sync.json"
	// PublicRunBundleFilenameSuffix names one run's assignment bundle artifact: the
	// run ID followed by this suffix.
	PublicRunBundleFilenameSuffix = ".assignments.jsonl.gz"
)

// Public feed layout object keys, relative to the bucket root or a mirror's
// public origin. pointer.json names the current digest-addressed objects.
const (
	PublicLayoutPointerKey          = "pointer.json"
	PublicLayoutReadModelPrefix     = "read-model/"
	PublicLayoutProofPrefix         = "proofs/"
	PublicLayoutRunsPrefix          = "runs/"
	PublicLayoutFixturesPrefix      = "fixtures/"
	PublicLayoutProofMetaPrefix     = "proof-meta/"
	PublicLayoutProofCatalogPrefix  = "proof-catalog/"
	PublicLayoutProofHeadKey        = "proof-head.json"
	PublicLayoutProofSegmentsPrefix = "proof-segments/"
	PublicLayoutHistoryPrefix       = "history/"
	PublicLayoutLiveStatusKey       = "live/status.json"
	PublicLayoutLiveRunsPrefix      = "live/runs/"
	PublicLayoutJSONSuffix          = ".json"
	PublicLayoutJSONGzipSuffix      = ".json.gz"
	PublicLayoutJSONLGzipSuffix     = ".jsonl.gz"
	// PublicLayoutSegmentChunkSize is the number of proof segments in one
	// proof-segments object. A chunk's name is its first segment index.
	PublicLayoutSegmentChunkSize = 1000
	// PublicLayoutHistoryPageRecords is the sequence span of one history page. A
	// page's name is the first sequence of its span.
	PublicLayoutHistoryPageRecords = 1000
	// PublicLiveStatusTailLimit bounds the activity tail in live/status.json. The
	// Explorer's LIVE_EVENT_RETENTION_LIMIT names the same bound.
	PublicLiveStatusTailLimit = 100

	PublicLayoutCacheImmutable = "public, max-age=31536000, immutable"
	PublicLayoutCachePointer   = "public, max-age=30"
	PublicLayoutCacheProofHead = "public, max-age=30"
	PublicLayoutCacheTail      = "public, max-age=60"
	PublicLayoutCacheHistory   = "public, max-age=3600"
	PublicLayoutCacheLive      = "public, max-age=10"
	PublicLayoutCacheLiveRun   = "public, max-age=60"
)

// Public feed schema and protocol version constants.
const (
	PublicFeedPointerSchemaVersion     = "2.0.0"
	PublicReadModelSchemaVersion       = "2.1.0"
	PublicLiveStatusSchemaVersion      = "1.0.0"
	PublicFeedProtocolVersion          = "1.0.0"
	PublicFeedSchemaVersion            = "1.0.0"
	PublicProofManifestSchemaVersion   = "1.0.0"
	PublicProofHeadSchemaVersion       = "1.0.0"
	PublicProofSegmentSchemaVersion    = "1.0.0"
	PublicProofCatalogSchemaVersion    = "1.0.0"
	PublicProofMirrorSyncSchemaVersion = "2.0.0"
	PublicFeedBatchMaxRecords          = 100
	PublicFeedBatchMaxBytes            = 4 << 20
	PublicFeedRecordMaxBytes           = 512 << 10
	PublicFeedRetryMaxAttempts         = 5
	PublicFeedRetryInitialBackoff      = 1
	PublicFeedRetryMaxBackoff          = 60
	PublicFeedAckWindowSeconds         = 300
	PublicFeedMaxArtifactBytes         = 64 << 20
	PublicFeedProofIngestMaxBytes      = 512 << 20
	PublicFeedKeyRegistrationMaxBytes  = 16 << 10
	// Bound one signed segment or legacy full-manifest request. A segmented
	// catalog grows across publications without a lifetime artifact ceiling.
	PublicFeedProofMaxArtifacts       = 12288
	PublicFeedFreshnessDelayedSeconds = 60
	PublicFeedFreshnessStaleSeconds   = 300
	PublicFeedFreshnessOfflineSeconds = 900
	PublicFeedAnonymousRatePerWindow  = 600
	PublicFeedAnonymousRateWindowSecs = 60
	PublicFeedAnonymousRateMaxClients = 10000
	// PublicFeedSSEMaxSubscribers bounds concurrent anonymous SSE streams on
	// PublicMirrorServer.
	PublicFeedSSEMaxSubscribers = 1000
	// PublicFeedSSEReplayMaxRecords caps how many retained records a single
	// SSE connect replays before switching to live broadcast.
	PublicFeedSSEReplayMaxRecords = 100
	// PublicFeedSSEQueueSize bounds per-subscriber buffered records before
	// emitting a truncation sentinel to slow readers.
	PublicFeedSSEQueueSize = 100
	// PublicFeedSSEKeepaliveSeconds emits comment keepalives so proxies and
	// CDNs keep idle SSE connections open.
	PublicFeedSSEKeepaliveSeconds = 15
	// PublicFeedEventRetentionMaxRecords is how many of the newest activity-event
	// records the snapshot store keeps per source. Older event records are pruned
	// at ingest and when snapshots are rebuilt.
	PublicFeedEventRetentionMaxRecords = 100
	// PublicMirrorBootstrapBuildBudgetSeconds is the safety-valve timeout of one
	// background bootstrap build flight. Reader request contexts bound how long
	// anyone waits; the budget only stops a wedged build, and is deliberately
	// generous so a cold snapshot-index seed can finish under sustained publish
	// load instead of being killed mid-stream and retried per request.
	PublicMirrorBootstrapBuildBudgetSeconds = 600
	// PublicMirrorBootstrapMaxConvergeRounds bounds the snapshot-delta catch-up
	// rounds one cold seed may take while publishers keep committing batches.
	PublicMirrorBootstrapMaxConvergeRounds = 16
	// PublicMirrorBootstrapFailureBackoffMaxSeconds caps the exponential backoff
	// between consecutive failed bootstrap builds for one source, so a persistently
	// failing build fails fast instead of pinning CPU on every request.
	PublicMirrorBootstrapFailureBackoffMaxSeconds = 60
	// Retain enough batches for a full homogeneous smoke matrix (~2.6k cells
	// plus lifecycle, result, and aggregate projections) without pruning the
	// prefix the evaluation explorer replays on cold load.
	PublicFeedMirrorRetainedBatches     = 25000
	PublicFeedMirrorRetainedRecordBytes = 128 << 20
	PublicFeedIngestTokenBytes          = 32
	PublicFeedZeroHashHex               = "0000000000000000000000000000000000000000000000000000000000000000"
)
