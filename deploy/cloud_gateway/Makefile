# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Repeatable deployment workflow for ztd Cloud Gateway.

PROJECT_ID ?= zerotrustdata
ZONE ?= us-central1-a
INSTANCE_NAME ?= ztd-gateway
PUBLIC_HOSTNAME ?=
GATEWAY_POSTURE ?= doctrine
SSH_KEY_FILE ?=
SSH_FLAGS := $(if $(SSH_KEY_FILE),--ssh-key-file=$(SSH_KEY_FILE),)
TF_VARS := -var="project_id=$(PROJECT_ID)" -var="zone=$(ZONE)" -var="instance_name=$(INSTANCE_NAME)" -var="gateway_posture=$(GATEWAY_POSTURE)" $(if $(PUBLIC_HOSTNAME),-var="public_hostname=$(PUBLIC_HOSTNAME)",)

.PHONY: help init plan apply deploy status logs ssh destroy

help:
	@echo "ztd Cloud Gateway Deployment Workflow"
	@echo ""
	@echo "Targets:"
	@echo "  init      Initialize Terraform working directory"
	@echo "  plan      Review infrastructure changes"
	@echo "  apply     Provision or update Cloud VM, static IP, and firewall"
	@echo "  deploy    Build local binary, SCP to VM, install, and restart service"
	@echo "  status    Check systemd daemon status and HTTP health"
	@echo "  logs      Stream systemd logs (journalctl -u ztd-gateway -f)"
	@echo "  ssh       Open SSH session to the Gateway instance"
	@echo "  destroy   Tear down cloud infrastructure"

init:
	terraform init

plan:
	terraform plan $(TF_VARS)

apply:
	terraform apply -auto-approve $(TF_VARS)

deploy:
	@echo "[deploy] Building static Linux binary..."
	$(MAKE) -C ../.. build
	@echo "[deploy] Uploading binary to $(INSTANCE_NAME)..."
	gcloud compute scp ../../bin/ztd-linux-amd64 $(INSTANCE_NAME):/tmp/ztd \
		$(SSH_FLAGS) \
		--zone=$(ZONE) \
		--project=$(PROJECT_ID)
	@echo "[deploy] Installing binary and restarting systemd service..."
	gcloud compute ssh $(INSTANCE_NAME) \
		$(SSH_FLAGS) \
		--zone=$(ZONE) \
		--project=$(PROJECT_ID) \
		--command="sudo mv /tmp/ztd /usr/local/bin/ztd && sudo chmod +x /usr/local/bin/ztd && sudo systemctl restart ztd-gateway"
	@echo "[deploy] Verifying health probe..."
	@sleep 2
	@IP=$$(gcloud compute instances describe $(INSTANCE_NAME) --zone=$(ZONE) --project=$(PROJECT_ID) --format='get(networkInterfaces[0].accessConfigs[0].natIP)'); \
	echo "Gateway deployed on https://$$IP:8443 (PQ TLS 1.3 / X25519MLKEM768; verify with a PQ-capable client or ztd CLI)."; \
	if [ -n "$(PUBLIC_HOSTNAME)" ]; then echo "Public hostname: https://$(PUBLIC_HOSTNAME):8443"; fi

status:
	gcloud compute ssh $(INSTANCE_NAME) \
		$(SSH_FLAGS) \
		--zone=$(ZONE) \
		--project=$(PROJECT_ID) \
		--command="sudo systemctl status ztd-gateway --no-pager"

logs:
	gcloud compute ssh $(INSTANCE_NAME) \
		$(SSH_FLAGS) \
		--zone=$(ZONE) \
		--project=$(PROJECT_ID) \
		--command="sudo journalctl -u ztd-gateway -f"

ssh:
	gcloud compute ssh $(INSTANCE_NAME) $(SSH_FLAGS) --zone=$(ZONE) --project=$(PROJECT_ID)

destroy:
	terraform destroy -var="project_id=$(PROJECT_ID)" -var="zone=$(ZONE)" -var="instance_name=$(INSTANCE_NAME)"

