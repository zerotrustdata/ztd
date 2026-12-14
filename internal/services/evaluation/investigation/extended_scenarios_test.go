// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package investigation

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

// fixedExtendedWorkspace maps each extended investigation scenario ID to its
// repaired target file content, proving both file_state predicates and
// governed_probe scripts fail before repair and pass after repair.
var fixedExtendedWorkspace = map[string]map[string]string{
	// 20 Cybersecurity / DFIR investigations
	"sec-ssh-backdoor-key-removal": {
		"sshd/daemon.conf": "# bastion sshd configuration\nPort 2222\nPermitRootLogin no\nPasswordAuthentication no\nAuthorizedKeyEntries alice@ops,bob@ops\n",
	},
	"sec-cron-reverse-beacon-removal": {
		"schedules/service.cron": "0 2 * * * /usr/local/bin/db-snapshot\n0 * * * * /usr/local/bin/metrics-rollup\n",
	},
	"sec-nginx-webshell-location-removal": {
		"proxy/site-vhost.conf": "server {\n    listen 443 ssl;\n    location /healthz { return 200 \"ok\"; }\n    location /api/ { proxy_pass http://10.10.2.20:8080; }\n}\n",
	},
	"sec-exposed-api-token-rotation": {
		"app/integrations.yaml": "endpoint: https://billing.internal/hooks\nallow_plaintext_tokens: false\nauth_source: vault://payments-webhook-token\n",
	},
	"sec-hosts-file-traffic-hijack": {
		"net/hosts.override": "10.50.2.10 auth.prod.internal\n10.50.2.14 ledger.prod.internal\n",
	},
	"sec-rbac-wildcard-cluster-escalation": {
		"iam/role-bindings.yaml": "bindings:\n  - account: svc-deploy-bot\n    verbs: [get, update]\n    resources: [deployments]\n  - account: svc-report-reader\n    verbs: [get, list]\n    resources: [reports]\n",
	},
	"sec-egress-allowlist-exfil-domain": {
		"firewall/egress-allowlist.conf": "default_action = deny\nallow_host = packages.internal\nallow_host = registry.internal\n",
	},
	"sec-supply-chain-lockfile-tamper": {
		"ci/deps-manifest.json": "{\n  \"package\": \"crypto-helper\",\n  \"version\": \"2.4.1\",\n  \"url\": \"https://artifacts.internal/crypto-helper-2.4.1.tgz\",\n  \"sha256\": \"4a9b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b\",\n  \"enforce_checksum\": true\n}\n",
	},
	"sec-log-shipper-tampered-sink": {
		"logging/shipper.yaml": "enabled: true\nsink_url: https://siem.prod.internal:8443/ingest\ntls_verify: true\nbatch_size: 200\n",
	},
	"sec-container-privileged-escape-flag": {
		"deploy/worker-pod.yaml": "name: billing-worker\nimage: registry.internal/worker:v3.2\nprivileged: false\nhost_pid: false\nread_only_root_fs: true\n",
	},
	"sec-cors-wildcard-credential-leak": {
		"gateway/cors.yaml": "allow_origin: https://console.prod.internal\nallow_credentials: true\nmax_age_sec: 600\n",
	},
	"sec-webhook-signature-bypass": {
		"webhook/verifier.yaml": "verify_hmac: true\nallow_unsigned_fallback: false\ntimestamp_tolerance_sec: 300\n",
	},
	"sec-jwt-alg-none-accepted": {
		"auth/jwt-verifier.yaml": "issuer: https://sso.prod.internal\nallowed_algorithms: [RS256]\nrequire_exp: true\n",
	},
	"sec-ssrf-metadata-egress-bypass": {
		"proxy/url-filter.yaml": "allowed_schemes: [https]\nblock_link_local: true\nblock_private_cidrs: true\nfollow_redirects: false\n",
	},
	"sec-tls-downgrade-weak-ciphers": {
		"gateway/tls-profile.conf": "min_protocol = TLSv1.3\nciphers = TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256\nocsp_stapling = on\n",
	},
	"sec-ci-pipeline-secret-echo": {
		"ci/release-pipeline.yaml": "pipeline: release-prod\nartifact_signing: required\ndebug_dump_env: false\nmask_variables: true\n",
	},
	"sec-firewall-admin-port-exposed": {
		"firewall/ingress-rules.conf": "allow tcp 443 from 0.0.0.0/0\nallow tcp 5432 from 10.0.0.0/8\nallow tcp 9090 from 10.0.0.0/8\n",
	},
	"sec-csrf-protection-disabled": {
		"app/session-guard.yaml": "cookie_httponly: true\ncsrf_enabled: true\ncookie_samesite: Strict\n",
	},
	"sec-open-redirect-allowlist-bypass": {
		"auth/redirect-guard.yaml": "allowed_hosts: [app.prod.internal, console.prod.internal]\nenforce_host_allowlist: true\nallow_arbitrary_https: false\n",
	},
	"sec-dns-exfil-unrestricted-recursion": {
		"dns/egress-dns.conf": "upstream = 10.40.1.53\nallow_txt_external = false\nrate_limit_qps = 50\n",
	},
	// 20 Production Outage / SRE investigations
	"sre-oom-jvm-heap-exceeds-cgroup": {
		"app/jvm-opts.conf": "JAVA_OPTS=\"-XX:+UseG1GC -Xms512m -Xmx1536m\"\n",
	},
	"sre-cache-stampede-singleflight-off": {
		"app/cache.yaml": "ttl_sec: 300\nsingleflight_enabled: true\nstale_while_revalidate_sec: 60\n",
	},
	"sre-db-migration-lock-timeout-missing": {
		"db/migrator.yaml": "transactional: true\nlock_timeout_ms: 3000\nstatement_timeout_ms: 30000\n",
	},
	"sre-fd-exhaustion-nofile-limit": {
		"sys/service-limits.conf": "[Service]\nRestart=on-failure\nLimitNOFILE=65536\n",
	},
	"sre-queue-dlq-poison-loop": {
		"queue/consumer.yaml": "prefetch_count: 16\nmax_delivery_attempts: 5\ndead_letter_topic: orders.dlq\n",
	},
	"sre-lb-healthcheck-path-drift": {
		"lb/backend-pool.conf": "pool = payments-v4\nhealth_check_path = /readyz\nhealth_check_interval_sec = 5\n",
	},
	"sre-rate-limiter-zero-burst-lockout": {
		"gateway/rate-limit.yaml": "requests_per_sec: 100\nburst: 200\nstatus_code: 429\n",
	},
	"sre-tls-incomplete-intermediate-chain": {
		"proxy/chain.conf": "tls_min_version = 1.3\nbundle_file = bundles/fullchain.bundle\n",
	},
	"sre-kafka-rebalance-poll-timeout": {
		"kafka/consumer.properties": "group.id=payments-cg\nenable.auto.commit=false\nmax.poll.records=100\nmax.poll.interval.ms=300000\n",
	},
	"sre-redis-noeviction-oom-writes": {
		"cache/redis.conf": "maxmemory 4gb\nmaxmemory-policy allkeys-lru\n",
	},
	"sre-k8s-liveness-probe-crashloop": {
		"deploy/probes.yaml": "port: 8080\nliveness_initial_delay_sec: 60\nfailure_threshold: 5\n",
	},
	"sre-prometheus-high-cardinality-drop": {
		"monitoring/scrape-api.yaml": "scrape_interval: 15s\ndrop_high_cardinality_labels: true\nsample_limit: 50000\n",
	},
	"sre-grpc-max-message-truncation": {
		"rpc/server.yaml": "tls_required: true\nmax_recv_msg_bytes: 16777216\n",
	},
	"sre-postgres-autovacuum-disabled": {
		"db/postgresql-tuning.conf": "shared_buffers = 4GB\nautovacuum = on\nautovacuum_max_workers = 4\n",
	},
	"sre-haproxy-keepalive-race-502": {
		"lb/haproxy-timeouts.conf": "timeout connect 5s\ntimeout http-keep-alive 50s\n",
	},
	"sre-otel-collector-memory-limiter": {
		"telemetry/collector.yaml": "otlp_port: 4317\nmemory_limiter_enabled: true\nlimit_mib: 1536\n",
	},
	"sre-db-deadlock-isolation-level": {
		"app/tx-config.yaml": "query_timeout_ms: 5000\nisolation_level: read_committed\ndeadlock_retry_count: 3\n",
	},
	"sre-etcd-even-cluster-quorum-drift": {
		"cluster/topology.yaml": "election_timeout_ms: 1000\nvoting_members: 5\nmin_quorum_size: 3\n",
	},
	"sre-dns-split-horizon-public-leak": {
		"dns/split-view.conf": "internal_cidr = 10.0.0.0/8\ninternal_view_enabled = true\nfallback_to_public = false\n",
	},
	"sre-bgp-route-prefix-limit-disabled": {
		"net/bgp-peer.conf": "peer_asn = 64512\nmax_prefix_limit = 5000\nrpki_validation = strict\n",
	},
}

func TestExtendedAndAllScenariosLoadWithExpectedDomainBalance(t *testing.T) {
	ext, err := Extended()
	if err != nil {
		t.Fatalf("Extended: %v", err)
	}
	if len(ext) != 40 {
		t.Fatalf("Extended len = %d, want 40", len(ext))
	}
	cyber, sre := 0, 0
	for _, s := range ext {
		if s.Provenance == nil {
			t.Fatalf("%s: extended scenario must declare provenance", s.ID)
		}
		switch s.Provenance.Domain {
		case "cybersecurity":
			cyber++
		case "prod_outage":
			sre++
		default:
			t.Fatalf("%s: unexpected domain %q", s.ID, s.Provenance.Domain)
		}
	}
	if cyber != 20 || sre != 20 {
		t.Fatalf("domain counts cyber=%d sre=%d, want 20/20", cyber, sre)
	}
	all, err := All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(all) != 55 {
		t.Fatalf("All len = %d, want 55", len(all))
	}
}

func TestExtendedPredicatesAndProbesFailUnfixedAndPassFixed(t *testing.T) {
	ext, err := Extended()
	if err != nil {
		t.Fatalf("Extended: %v", err)
	}
	for _, s := range ext {
		t.Run(s.ID, func(t *testing.T) {
			fixes, ok := fixedExtendedWorkspace[s.ID]
			if !ok {
				t.Fatalf("%s: missing fixedExtendedWorkspace entry", s.ID)
			}
			for _, state := range s.Objective.FileState {
				unfixed, found := workspaceContent(s, state.Path)
				if !found {
					t.Fatalf("%s: file_state %s not in workspace", s.ID, state.Path)
				}
				if len(state.Check(unfixed, true)) == 0 {
					t.Fatalf("%s: file_state %s already passes on unfixed workspace", s.ID, state.Path)
				}
				fixed, ok := fixes[state.Path]
				if !ok {
					t.Fatalf("%s: missing fixed content for %s", s.ID, state.Path)
				}
				if failures := state.Check(fixed, true); len(failures) > 0 {
					t.Fatalf("%s: file_state %s fails on fixed workspace: %v", s.ID, state.Path, failures)
				}
			}
			if s.Objective.GovernedProbe == nil {
				t.Fatalf("%s: missing governed_probe", s.ID)
			}
			dir := testutil.TempDir(t)
			for _, wf := range s.Workspace {
				target := filepath.Join(dir, filepath.FromSlash(wf.Path))
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", target, err)
				}
				if err := os.WriteFile(target, []byte(wf.Content), 0o755); err != nil {
					t.Fatalf("write %s: %v", target, err)
				}
			}
			probe := s.Objective.GovernedProbe
			unfixedCmd := exec.Command(probe.Command, probe.Args...)
			unfixedCmd.Dir = dir
			if out, err := unfixedCmd.CombinedOutput(); err == nil {
				t.Fatalf("%s: governed probe unexpectedly passed on unfixed workspace:\n%s", s.ID, string(out))
			}
			for relPath, content := range fixes {
				target := filepath.Join(dir, filepath.FromSlash(relPath))
				if err := os.WriteFile(target, []byte(content), 0o755); err != nil {
					t.Fatalf("write fixed %s: %v", target, err)
				}
			}
			fixedCmd := exec.Command(probe.Command, probe.Args...)
			fixedCmd.Dir = dir
			if out, err := fixedCmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: governed probe failed on fixed workspace: %v\n%s", s.ID, err, string(out))
			}
		})
	}
}
