# Copyright 2018 The Kubernetes Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# If you update this file, please follow
# https://suva.sh/posts/well-documented-makefiles

# Ensure Make is run with bash shell as some syntax below is bash-specific
SHELL:=/usr/bin/env bash

.DEFAULT_GOAL:=help

GO_VERSION ?= 1.26.12
GO := $(shell type -P go)
# Use GOPROXY environment variable if set
ifneq ($(GO),)
	GOPROXY := $(shell $(GO) env GOPROXY)
endif
ifeq ($(GOPROXY),)
	GOPROXY := https://proxy.golang.org
endif
export GOPROXY

# Active module mode, as we use go modules to manage dependencies
export GO111MODULE=on

# Directories.
# Full directory of where the Makefile resides
ROOT_DIR := $(shell dirname $(realpath $(firstword $(MAKEFILE_LIST))))
TOOLS_DIR := hack/tools
APIS_DIR := api
WEBHOOKS_DIR := internal/webhooks
TEST_DIR := test
BIN_DIR := bin
TOOLS_BIN_DIR :=  $(abspath $(TOOLS_DIR)/$(BIN_DIR))
FAKE_APISERVER_DIR := hack/fake-apiserver
MAKE_ROOT_DIR := $(CURDIR)

# Set --output-base for conversion-gen if we are not within GOPATH
ifneq ($(GO),)
ifneq ($(abspath $(ROOT_DIR)),$(shell $(GO) env GOPATH)/src/github.com/metal3-io/cluster-api-provider-metal3)
	CONVERSION_GEN_OUTPUT_BASE := --output-base=$(ROOT_DIR)
endif
endif

# Binaries.
CONTROLLER_GEN := $(TOOLS_BIN_DIR)/controller-gen
GOLANGCI_LINT_BIN := golangci-lint
GOLANGCI_LINT := $(TOOLS_BIN_DIR)/$(GOLANGCI_LINT_BIN)
GOLANGCI_LINT_KAL_BIN := golangci-lint-kube-api-linter
GOLANGCI_LINT_KAL := $(TOOLS_BIN_DIR)/$(GOLANGCI_LINT_KAL_BIN)
MOCKGEN := $(TOOLS_BIN_DIR)/mockgen
CONVERSION_GEN := $(TOOLS_BIN_DIR)/conversion-gen
KUBEBUILDER := $(TOOLS_BIN_DIR)/kubebuilder
KUSTOMIZE_BIN := kustomize
KUSTOMIZE := $(TOOLS_BIN_DIR)/$(KUSTOMIZE_BIN)
ENVSUBST_BIN := envsubst
ENVSUBST := $(TOOLS_BIN_DIR)/$(ENVSUBST_BIN)-drone
SETUP_ENVTEST_BIN := setup-envtest
SETUP_ENVTEST = $(abspath $(TOOLS_BIN_DIR)/$(SETUP_ENVTEST_BIN))
SETUP_ENVTEST_PKG := sigs.k8s.io/controller-runtime/tools/setup-envtest
GINKGO_BIN := ginkgo
GINKGO := $(TOOLS_BIN_DIR)/$(GINKGO_BIN)
GINKGO_PKG := github.com/onsi/ginkgo/v2/ginkgo
CRDOC_BIN := crdoc
CRDOC := $(TOOLS_BIN_DIR)/$(CRDOC_BIN)
CRDOC_PKG := fybrik.io/crdoc
CRDOC_VER := v0.6.4

# Helper function to get dependency version from go.mod
get_go_version = $(shell $(GO) list -m $1 | awk '{print $$2}')
ifneq ($(GO),)
	GINKGO_VER := $(call get_go_version,github.com/onsi/ginkgo/v2)
	# Pin setup-envtest to the controller-runtime version from go.mod rather than a
	# mutable release branch. The tools/setup-envtest submodule is tagged in lockstep
	# with controller-runtime, so this stays in sync and resolves to an immutable,
	# checksum-verified semver tag.
	SETUP_ENVTEST_VER := $(call get_go_version,sigs.k8s.io/controller-runtime)
endif
ENVTEST_K8S_VERSION := 1.37.x

# Define Docker related variables. Releases should modify and double check these vars.
# REGISTRY ?= gcr.io/$(shell gcloud config get-value project)
REGISTRY ?= quay.io/metal3-io
IMAGE_NAME ?= cluster-api-provider-metal3
CONTROLLER_IMG ?= $(REGISTRY)/$(IMAGE_NAME)
BMO_IMAGE_NAME ?= baremetal-operator
BMO_CONTROLLER_IMG ?= $(REGISTRY)/$(BMO_IMAGE_NAME)
TEST_EXTENSION_IMG ?= $(REGISTRY)/test-extension:$(TAG)
TAG ?= v1beta1
BMO_TAG ?= capm3-$(TAG)
FKAS_TAG ?= latest
E2E_TAG ?= e2e
ARCH ?= $(shell go env GOARCH)
ALL_ARCH = amd64 arm arm64 ppc64le s390x

# Allow overriding manifest generation destination directory
MANIFEST_ROOT ?= config
CRD_ROOT ?= $(MANIFEST_ROOT)/crd/bases
METAL3_CRD_ROOT ?= $(MANIFEST_ROOT)/crd/metal3
METAL3_BMH_CRS ?= $(ROOT_DIR)/examples/metal3plane/hosts.yaml
WEBHOOK_ROOT ?= $(MANIFEST_ROOT)/webhook
RBAC_ROOT ?= $(MANIFEST_ROOT)/rbac

# Allow overriding the imagePullPolicy
PULL_POLICY ?= IfNotPresent

ENVTEST_OS := linux
ifeq ($(shell uname -s), Darwin)
	ENVTEST_OS := darwin
endif

## --------------------------------------
## Help
## --------------------------------------

help:  # Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[0-9A-Za-z_-]+:.*?##/ { printf "  \033[36m%-50s\033[0m %s\n", $$1, $$2 } /^\$$\([0-9A-Za-z_-]+\):.*?##/ { gsub("_","-", $$1); printf "  \033[36m%-50s\033[0m %s\n", tolower(substr($$1, 3, length($$1)-7)), $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

## --------------------------------------
## Testing
## --------------------------------------
##@ tests:

export KUBEBUILDER_ENVTEST_KUBERNETES_VERSION ?= 1.37.0
KUBEBUILDER_ASSETS ?= $(shell $(SETUP_ENVTEST) use --use-env -p path $(KUBEBUILDER_ENVTEST_KUBERNETES_VERSION))

.PHONY: setup-envtest
setup-envtest: $(SETUP_ENVTEST) ## Set up envtest (download kubebuilder assets)
	@echo KUBEBUILDER_ASSETS=$(KUBEBUILDER_ASSETS)

.PHONY: unit
unit: $(SETUP_ENVTEST) ## Run unit test
	$(shell $(SETUP_ENVTEST) use -p env --os $(ENVTEST_OS) --arch $(ARCH) $(ENVTEST_K8S_VERSION)) && \
	$(GO) test ./controllers/... ./baremetal/... \
		--ginkgo.no-color=$(GINKGO_NOCOLOR) \
		$(GO_TEST_FLAGS) \
		$(GINKGO_TEST_FLAGS) \
		-coverprofile ./cover.out && \
	cd $(APIS_DIR) && \
	$(GO) test ./... \
		$(GO_TEST_FLAGS) \
		-coverprofile ./cover.out && \
	cd .. && \
	cd $(WEBHOOKS_DIR) && \
	$(GO) test ./... \
		$(GO_TEST_FLAGS) \
		-coverprofile ./cover.out && \
	cd $(ROOT_DIR)/$(TOOLS_DIR) && \
	$(GO) test -tags tools ./release/... \
		$(GO_TEST_FLAGS)

unit-cover: unit
	$(GO) tool cover -func=./api/cover.out
	$(GO) tool cover -func=./cover.out

unit-verbose: ## Run unit test
	GO_TEST_FLAGS=-v GINKGO_TEST_FLAGS=-ginkgo.v $(MAKE) unit

unit-cover-verbose:
	GO_TEST_FLAGS=-v GINKGO_TEST_FLAGS=-ginkgo.v $(MAKE) unit-cover

.PHONY: test
test: lint unit fuzz-run ## Run tests

## Fuzz testing variables
FUZZ_TIME ?= 5s

.PHONY: fuzz
fuzz: ## Run fuzz tests with seed corpus (no fuzzing, regression test only)
	cd test/fuzz && $(GO) test -race -v -run='^Fuzz' ./...

.PHONY: fuzz-run
fuzz-run: ## Run all fuzz tests sequentially with fuzzing enabled (use FUZZ_TIME=duration)
	@echo "Discovering fuzz tests..."
	@cd test/fuzz ; \
	summary="" fail=0; \
	for fuzz_test in $$($(GO) test -list='Fuzz.*' ./... | grep '^Fuzz'); do \
		echo "Running $$fuzz_test for $(FUZZ_TIME)..."; \
		if $(GO) test -run=^$$ -fuzz=$$fuzz_test -fuzztime='$(FUZZ_TIME)' ./...; then \
			summary="$$summary\n  PASS  $$fuzz_test"; \
		else \
			summary="$$summary\n  FAIL  $$fuzz_test"; fail=1; \
		fi; \
	done; \
	printf "\n===== Fuzz Test Summary ($(FUZZ_TIME) each) =====\n"; \
	printf '%b\n' "$$summary"; \
	if [ "$$fail" -eq 0 ]; then printf "\nAll fuzz tests passed!\n"; else printf "\nSome fuzz tests failed.\n"; exit 1; fi

.PHONY: test-e2e
test-e2e: ## Run e2e tests with capi e2e testing framework
	./scripts/ci-e2e.sh

.PHONY: test-clusterclass-e2e
test-clusterclass-e2e: ## Run e2e tests with capi e2e testing framework
	CLUSTER_TOPOLOGY=true GINKGO_FOCUS=basic ./scripts/ci-e2e.sh

GINKGO_NOCOLOR ?= false
ARTIFACTS ?= $(ROOT_DIR)/_artifacts
E2E_CONF_FILE ?= $(ROOT_DIR)/test/e2e/config/e2e_conf.yaml
E2E_OUT_DIR ?= $(ROOT_DIR)/test/e2e/_out
E2E_CONF_FILE_ENVSUBST ?= $(E2E_OUT_DIR)/$(notdir $(E2E_CONF_FILE))
SKIP_CLEANUP ?= false
SKIP_CREATE_MGMT_CLUSTER ?= false
PROVISIONING_NETWORK_NAME ?= provisioning-e2e
EXTERNAL_NETWORK_NAME ?= external-e2e
# Name of the kind management cluster (must match managementClusterName in
# test/e2e/config/e2e_conf.yaml).
MANAGEMENT_CLUSTER_NAME ?= capm3-e2e
# Storage path of the libvirt pool created by vbmctl (see vbmctl.yaml.tmpl).
LIBVIRT_POOL_PATH ?= /tmp/pool_capm3

## Processes e2e_conf file
.PHONY: e2e-substitutions
e2e-substitutions: $(ENVSUBST)
	mkdir -p $(E2E_OUT_DIR)/main
	mkdir -p $(E2E_OUT_DIR)/v1.15
	mkdir -p $(E2E_OUT_DIR)/v1.14
	mkdir -p $(E2E_OUT_DIR)/v1.13
	mkdir -p $(E2E_OUT_DIR)/v1.12
	$(ENVSUBST) < $(E2E_CONF_FILE) > $(E2E_CONF_FILE_ENVSUBST)

## --------------------------------------
## Templates
## --------------------------------------
##@ templates
E2E_TEMPLATES_DIR ?= $(ROOT_DIR)/test/e2e/data/infrastructure-metal3
.PHONY: cluster-templates cluster-templates-main cluster-templates-main-v1beta1 cluster-templates-v1.15 cluster-templates-v1.14 cluster-templates-v1.13 cluster-templates-v1.12
cluster-templates: cluster-templates-main cluster-templates-main-v1beta1 cluster-templates-v1.15 cluster-templates-v1.14 cluster-templates-v1.13 cluster-templates-v1.12
	mkdir -p $(ARTIFACTS)/templates
	cp -r $(E2E_OUT_DIR)/. $(ARTIFACTS)/templates/

.PHONY: clusterclass-templates clusterclass-templates-main clusterclass-templates-v1.15 clusterclass-templates-v1.14 clusterclass-templates-v1.13 clusterclass-templates-v1.12
clusterclass-templates: clusterclass-templates-main clusterclass-templates-v1.15 clusterclass-templates-v1.14 clusterclass-templates-v1.13 clusterclass-templates-v1.12
	mkdir -p $(ARTIFACTS)/templates
	cp -r $(E2E_OUT_DIR)/. $(ARTIFACTS)/templates/

.PHONY: cluster-templates-main
cluster-templates-main: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/main
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-ubuntu > $(E2E_OUT_DIR)/main/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-centos > $(E2E_OUT_DIR)/main/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-opensuse-leap > $(E2E_OUT_DIR)/main/cluster-template-opensuse-leap.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-centos-fake > $(E2E_OUT_DIR)/main/cluster-template-centos-fake.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/clusterclass-metal3 > $(E2E_OUT_DIR)/main/clusterclass-metal3.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-upgrade-workload > $(E2E_OUT_DIR)/main/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-centos-md-remediation > $(E2E_OUT_DIR)/main/cluster-template-centos-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-ubuntu-md-remediation > $(E2E_OUT_DIR)/main/cluster-template-ubuntu-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-ubuntu-md-taints > $(E2E_OUT_DIR)/main/cluster-template-ubuntu-md-taints.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-centos-md-taints > $(E2E_OUT_DIR)/main/cluster-template-centos-md-taints.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-ubuntu-failure-domain > $(E2E_OUT_DIR)/main/cluster-template-ubuntu-failure-domain.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-centos-failure-domain > $(E2E_OUT_DIR)/main/cluster-template-centos-failure-domain.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/cluster-template-opensuse-leap-failure-domain > $(E2E_OUT_DIR)/main/cluster-template-opensuse-leap-failure-domain.yaml
	touch $(E2E_OUT_DIR)/main/clusterclass.yaml

.PHONY: cluster-templates-main-v1beta1
cluster-templates-main-v1beta1: $(KUSTOMIZE) ## Generate cluster templates for main-v1beta1
	mkdir -p $(E2E_OUT_DIR)/main
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main-v1beta1/cluster-template-centos > $(E2E_OUT_DIR)/main/cluster-template-centos-v1beta1.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main-v1beta1/cluster-template-ubuntu > $(E2E_OUT_DIR)/main/cluster-template-ubuntu-v1beta1.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main-v1beta1/cluster-template-centos-md-remediation > $(E2E_OUT_DIR)/main/cluster-template-centos-md-remediation-v1beta1.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main-v1beta1/cluster-template-centos-md-taints > $(E2E_OUT_DIR)/main/cluster-template-centos-md-taints-v1beta1.yaml

.PHONY: clusterclass-templates-main
clusterclass-templates-main: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/main
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/clusterclass-template-ubuntu > $(E2E_OUT_DIR)/main/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/clusterclass-template-centos > $(E2E_OUT_DIR)/main/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/clusterclass-template-upgrade-workload > $(E2E_OUT_DIR)/main/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/main/clusterclass > $(E2E_OUT_DIR)/main/clusterclass.yaml

.PHONY: cluster-templates-v1.15
cluster-templates-v1.15: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.15
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-ubuntu > $(E2E_OUT_DIR)/v1.15/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-centos > $(E2E_OUT_DIR)/v1.15/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-centos-fake > $(E2E_OUT_DIR)/v1.15/cluster-template-centos-fake.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/clusterclass-metal3 > $(E2E_OUT_DIR)/v1.15/clusterclass-metal3.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-upgrade-workload > $(E2E_OUT_DIR)/v1.15/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-centos-md-remediation > $(E2E_OUT_DIR)/v1.15/cluster-template-centos-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-ubuntu-md-remediation > $(E2E_OUT_DIR)/v1.15/cluster-template-ubuntu-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-opensuse-leap > $(E2E_OUT_DIR)/v1.15/cluster-template-opensuse-leap.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-ubuntu-md-taints > $(E2E_OUT_DIR)/v1.15/cluster-template-ubuntu-md-taints.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/cluster-template-centos-md-taints > $(E2E_OUT_DIR)/v1.15/cluster-template-centos-md-taints.yaml
	touch $(E2E_OUT_DIR)/v1.15/clusterclass.yaml

.PHONY: cluster-templates-v1.14
cluster-templates-v1.14: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.14
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/cluster-template-ubuntu > $(E2E_OUT_DIR)/v1.14/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/cluster-template-centos > $(E2E_OUT_DIR)/v1.14/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/cluster-template-centos-fake > $(E2E_OUT_DIR)/v1.14/cluster-template-centos-fake.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/clusterclass-metal3 > $(E2E_OUT_DIR)/v1.14/clusterclass-metal3.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/cluster-template-upgrade-workload > $(E2E_OUT_DIR)/v1.14/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/cluster-template-centos-md-remediation > $(E2E_OUT_DIR)/v1.14/cluster-template-centos-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/cluster-template-ubuntu-md-remediation > $(E2E_OUT_DIR)/v1.14/cluster-template-ubuntu-md-remediation.yaml
	touch $(E2E_OUT_DIR)/v1.14/clusterclass.yaml

.PHONY: cluster-templates-v1.13
cluster-templates-v1.13: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.13
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/cluster-template-ubuntu > $(E2E_OUT_DIR)/v1.13/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/cluster-template-centos > $(E2E_OUT_DIR)/v1.13/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/cluster-template-centos-fake > $(E2E_OUT_DIR)/v1.13/cluster-template-centos-fake.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/clusterclass-metal3 > $(E2E_OUT_DIR)/v1.13/clusterclass-metal3.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/cluster-template-upgrade-workload > $(E2E_OUT_DIR)/v1.13/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/cluster-template-centos-md-remediation > $(E2E_OUT_DIR)/v1.13/cluster-template-centos-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/cluster-template-ubuntu-md-remediation > $(E2E_OUT_DIR)/v1.13/cluster-template-ubuntu-md-remediation.yaml
	touch $(E2E_OUT_DIR)/v1.13/clusterclass.yaml

.PHONY: cluster-templates-v1.12
cluster-templates-v1.12: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.12
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/cluster-template-ubuntu > $(E2E_OUT_DIR)/v1.12/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/cluster-template-centos > $(E2E_OUT_DIR)/v1.12/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/cluster-template-centos-fake > $(E2E_OUT_DIR)/v1.12/cluster-template-centos-fake.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/clusterclass-metal3 > $(E2E_OUT_DIR)/v1.12/clusterclass-metal3.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/cluster-template-upgrade-workload > $(E2E_OUT_DIR)/v1.12/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/cluster-template-centos-md-remediation > $(E2E_OUT_DIR)/v1.12/cluster-template-centos-md-remediation.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/cluster-template-ubuntu-md-remediation > $(E2E_OUT_DIR)/v1.12/cluster-template-ubuntu-md-remediation.yaml
	touch $(E2E_OUT_DIR)/v1.12/clusterclass.yaml

.PHONY: clusterclass-templates-v1.15
clusterclass-templates-v1.15: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.15
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/clusterclass-template-ubuntu > $(E2E_OUT_DIR)/v1.15/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/clusterclass-template-centos > $(E2E_OUT_DIR)/v1.15/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/clusterclass-template-upgrade-workload > $(E2E_OUT_DIR)/v1.15/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.15/clusterclass > $(E2E_OUT_DIR)/v1.15/clusterclass.yaml

.PHONY: clusterclass-templates-v1.14
clusterclass-templates-v1.14: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.14
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/clusterclass-template-ubuntu > $(E2E_OUT_DIR)/v1.14/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/clusterclass-template-centos > $(E2E_OUT_DIR)/v1.14/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/clusterclass-template-upgrade-workload > $(E2E_OUT_DIR)/v1.14/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.14/clusterclass > $(E2E_OUT_DIR)/v1.14/clusterclass.yaml

.PHONY: clusterclass-templates-v1.13
clusterclass-templates-v1.13: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.13
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/clusterclass-template-ubuntu > $(E2E_OUT_DIR)/v1.13/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/clusterclass-template-centos > $(E2E_OUT_DIR)/v1.13/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/clusterclass-template-upgrade-workload > $(E2E_OUT_DIR)/v1.13/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.13/clusterclass > $(E2E_OUT_DIR)/v1.13/clusterclass.yaml

.PHONY: clusterclass-templates-v1.12
clusterclass-templates-v1.12: $(KUSTOMIZE) ## Generate cluster templates
	mkdir -p $(E2E_OUT_DIR)/v1.12
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/clusterclass-template-ubuntu > $(E2E_OUT_DIR)/v1.12/cluster-template-ubuntu.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/clusterclass-template-centos > $(E2E_OUT_DIR)/v1.12/cluster-template-centos.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/clusterclass-template-upgrade-workload > $(E2E_OUT_DIR)/v1.12/cluster-template-upgrade-workload.yaml
	$(KUSTOMIZE) build $(E2E_TEMPLATES_DIR)/v1.12/clusterclass > $(E2E_OUT_DIR)/v1.12/clusterclass.yaml

## --------------------------------------
## E2E Testing
## --------------------------------------

GINKGO_FOCUS ?=
GINKGO_SKIP ?=
GINKGO_TIMEOUT ?= 6h

space :=  $(subst ,, )

FOCUS_LABELS := $(strip $(GINKGO_FOCUS))
SKIP_LABELS := $(strip $(GINKGO_SKIP))

FOCUS_EXPR := $(subst $(space), && ,$(FOCUS_LABELS))
SKIP_EXPR := $(subst $(space), && !,$(SKIP_LABELS))

LABEL_FILTER :=
ifneq ($(FOCUS_LABELS),)
	LABEL_FILTER := $(FOCUS_EXPR)
endif

ifneq ($(SKIP_LABELS),)
ifneq ($(LABEL_FILTER),)
	LABEL_FILTER := $(LABEL_FILTER) && !$(SKIP_EXPR)
else
	LABEL_FILTER := !$(SKIP_EXPR)
endif
endif

.PHONY: e2e-tests
e2e-tests: CONTAINER_RUNTIME=docker # Only using docker for e2e tests, as we are using vbmctl to create the virtual bare metal lab
export CONTAINER_RUNTIME

e2e-tests: $(GINKGO) e2e-substitutions cluster-templates # This target should be called from scripts/ci-e2e.sh
	$(GINKGO) --timeout=$(GINKGO_TIMEOUT) -v --trace --tags=e2e  \
		--show-node-events --no-color=$(GINKGO_NOCOLOR) \
		--junit-report="junit.e2e_suite.1.xml" \
		--label-filter="$(LABEL_FILTER)" "$(ROOT_DIR)/$(TEST_DIR)/e2e/" -- \
		-e2e.artifacts-folder="$(ARTIFACTS)" \
		-e2e.config="$(E2E_CONF_FILE_ENVSUBST)" \
		-e2e.skip-resource-cleanup=$(SKIP_CLEANUP) \
		-e2e.use-existing-cluster=$(SKIP_CREATE_MGMT_CLUSTER)

	rm $(E2E_CONF_FILE_ENVSUBST)

.PHONY: e2e-clusterclass-tests
e2e-clusterclass-tests: CONTAINER_RUNTIME?=docker # Env variable can override this default
export CONTAINER_RUNTIME

e2e-clusterclass-tests: $(GINKGO) e2e-substitutions clusterclass-templates # This target should be called from scripts/ci-e2e.sh
	$(GINKGO) --timeout=$(GINKGO_TIMEOUT) -v --trace --tags=e2e  \
		--show-node-events --no-color=$(GINKGO_NOCOLOR) \
		--junit-report="junit.e2e_suite.1.xml" \
		--focus="$(GINKGO_FOCUS)" $(_SKIP_ARGS) "$(ROOT_DIR)/$(TEST_DIR)/e2e/" -- \
		-e2e.artifacts-folder="$(ARTIFACTS)" \
		-e2e.config="$(E2E_CONF_FILE_ENVSUBST)" \
		-e2e.skip-resource-cleanup=$(SKIP_CLEANUP) \
		-e2e.use-existing-cluster=$(SKIP_CREATE_MGMT_CLUSTER)

	rm $(E2E_CONF_FILE_ENVSUBST)

## --------------------------------------
## Build
## --------------------------------------
##@ build:

.PHONY: build
build: binaries build-api build-e2e ## Builds all CAPM3 modules

.PHONY: binaries
binaries: manager ## Builds and installs all binaries

.PHONY: manager
manager: ## Build manager binary.
	$(GO) build -o $(BIN_DIR)/manager .

.PHONY: build-api
build-api: ## Builds api directory.
	cd $(APIS_DIR) && $(GO) build ./...

.PHONY: build-e2e
build-e2e: ## Builds test directory.
	cd $(TEST_DIR) && $(GO) build ./...

.PHONY: build-fkas
build-fkas: ## Builds fkas directory.
	cd $(FAKE_APISERVER_DIR) && $(GO) build ./...

## --------------------------------------
## Tooling Binaries
## --------------------------------------
##@ tools:

$(CONTROLLER_GEN): $(TOOLS_DIR)/go.mod # Build controller-gen from tools folder.
	cd $(TOOLS_DIR) && $(GO) build -tags=tools -o $(BIN_DIR)/controller-gen sigs.k8s.io/controller-tools/cmd/controller-gen

$(GOLANGCI_LINT):
	hack/ensure-golangci-lint.sh $(TOOLS_DIR)/$(BIN_DIR)

.PHONY: $(GOLANGCI_LINT_BIN)
$(GOLANGCI_LINT_BIN): $(GOLANGCI_LINT) ## Build a local copy of golangci-lint.

$(GOLANGCI_LINT_KAL):
	cd $(TOOLS_DIR) && ${GOLANGCI_LINT} custom

.PHONY: $(GOLANGCI_LINT_KAL_BIN)
$(GOLANGCI_LINT_KAL_BIN): $(GOLANGCI_LINT_KAL) # Build golangci-lint-kal from custom configuration.

$(MOCKGEN): $(TOOLS_DIR)/go.mod
	cd $(TOOLS_DIR) && $(GO) build -tags=tools -o $(BIN_DIR)/mockgen go.uber.org/mock/mockgen

$(CONVERSION_GEN): $(TOOLS_DIR)/go.mod
	cd $(TOOLS_DIR) && $(GO) build -tags=tools -o $(BIN_DIR)/conversion-gen k8s.io/code-generator/cmd/conversion-gen

$(KUBEBUILDER): $(TOOLS_DIR)/go.mod
	cd $(TOOLS_DIR) && ./install_kubebuilder.sh

$(SETUP_ENVTEST):
	GOBIN=$(TOOLS_BIN_DIR) $(GO) install $(SETUP_ENVTEST_PKG)@$(SETUP_ENVTEST_VER)

.PHONY: $(GINKGO_BIN)
$(GINKGO_BIN): $(GINKGO) ## Build a local copy of ginkgo.

.PHONY: $(GINKGO)
$(GINKGO):
	GOBIN=$(TOOLS_BIN_DIR) $(GO) install $(GINKGO_PKG)@$(GINKGO_VER)

# crdoc --version does not report the installed release, so always run go
# install and let it settle on the pinned version.
.PHONY: $(CRDOC)
$(CRDOC):
	GOBIN=$(TOOLS_BIN_DIR) $(GO) install $(CRDOC_PKG)@$(CRDOC_VER)

$(ENVSUBST):
	rm -f $(TOOLS_BIN_DIR)/$(ENVSUBST_BIN)*
	cd $(TOOLS_DIR) && $(GO) build -tags=tools -o $(BIN_DIR)/envsubst-drone github.com/drone/envsubst/cmd/envsubst
	ln -sf envsubst-drone $(TOOLS_BIN_DIR)/$(ENVSUBST_BIN)

.PHONY: $(KUSTOMIZE_BIN)
$(KUSTOMIZE_BIN): $(KUSTOMIZE) ## Build a local copy of kustomize.

.PHONY: $(KUSTOMIZE)
$(KUSTOMIZE): $(TOOLS_DIR)/go.mod
	cd $(TOOLS_DIR) && $(GO) build -tags=tools -o $(BIN_DIR)/$(KUSTOMIZE_BIN) sigs.k8s.io/kustomize/kustomize/v5

.PHONY: $(ENVSUBST_BIN)
$(ENVSUBST_BIN): $(ENVSUBST) ## Build envsubst from tools folder.

## --------------------------------------
## Linting
## --------------------------------------
##@ linters:

.PHONY: lint
lint: $(GOLANGCI_LINT) $(GOLANGCI_LINT_KAL) ## Lint codebase
	$(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(APIS_DIR) && $(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(TEST_DIR) && $(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(FAKE_APISERVER_DIR) && $(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(APIS_DIR) && $(GOLANGCI_LINT_KAL) run -v --config $(ROOT_DIR)/.golangci-kal.yaml $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m

.PHONY: kube-api-lint
kube-api-lint: $(GOLANGCI_LINT) $(GOLANGCI_LINT_KAL) ## Run kube-api-linter on the codebase
	cd $(APIS_DIR) && $(GOLANGCI_LINT_KAL) run -v --config $(ROOT_DIR)/.golangci-kal.yaml $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m

.PHONY: golangci
golangci: $(GOLANGCI_LINT) ## Run golangci-lint over all modules (CI)
	$(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(APIS_DIR) && $(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(TEST_DIR) && $(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m
	cd $(FAKE_APISERVER_DIR) && $(GOLANGCI_LINT) run -v $(GOLANGCI_LINT_EXTRA_ARGS) --timeout=15m

.PHONY: lint-fix
lint-fix: $(GOLANGCI_LINT) ## Lint the codebase and run auto-fixers if supported by the linter
	GOLANGCI_LINT_EXTRA_ARGS=--fix $(MAKE) lint

# Run manifest validation
.PHONY: manifest-lint
manifest-lint:
	./hack/manifestlint.sh

## --------------------------------------
## Generate
## --------------------------------------
##@ generate:

.PHONY: modules
modules: ## Runs go mod to ensure proper vendoring.
	$(GO) mod tidy
	$(GO) mod verify
	cd $(TOOLS_DIR) && $(GO) mod tidy
	cd $(TOOLS_DIR) && $(GO) mod verify
	cd $(APIS_DIR) && $(GO) mod tidy
	cd $(APIS_DIR) && $(GO) mod verify
	cd $(TEST_DIR) && $(GO) mod tidy
	cd $(TEST_DIR) && $(GO) mod verify
	cd $(FAKE_APISERVER_DIR) && $(GO) mod tidy
	cd $(FAKE_APISERVER_DIR) && $(GO) mod verify

.PHONY: generate
generate: ## Generate code
	$(MAKE) generate-go
	$(MAKE) generate-manifests
	$(MAKE) generate-api-docs

.PHONY: generate-go
generate-go: $(CONTROLLER_GEN) $(MOCKGEN) $(CONVERSION_GEN) $(KUBEBUILDER) $(KUSTOMIZE) ## Runs Go related generate targets
	$(MAKE) clean-generated-deepcopy SRC_DIRS="./api"
	$(GO) generate ./...
	cd $(APIS_DIR) && $(GO) generate ./...

	cd $(WEBHOOKS_DIR) && $(GO) generate ./...

	cd ./api && $(CONTROLLER_GEN) \
		paths=./... \
		object:headerFile=../hack/boilerplate/boilerplate.generatego.txt

	cd $(APIS_DIR) && $(CONVERSION_GEN) \
		--output-file=zz_generated.conversion.go \
		--go-header-file=../hack/boilerplate/boilerplate.generatego.txt \
		./v1beta1

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.metal3cluster_manager.go \
	  -source=./baremetal/metal3cluster_manager.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		ClusterManagerInterface

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.metal3machine_manager.go \
	  -source=./baremetal/metal3machine_manager.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		MachineManagerInterface

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.metal3datatemplate_manager.go \
	  -source=./baremetal/metal3datatemplate_manager.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		DataTemplateManagerInterface

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.metal3machinetemplate_manager.go \
	  -source=./baremetal/metal3machinetemplate_manager.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		TemplateManagerInterface

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.metal3data_manager.go \
	  -source=./baremetal/metal3data_manager.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		DataManagerInterface

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.metal3remediation_manager.go \
	  -source=./baremetal/metal3remediation_manager.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		RemediationManagerInterface

	$(MOCKGEN) \
	  -destination=./baremetal/mocks/zz_generated.manager_factory.go \
	  -source=./baremetal/manager_factory.go \
		-package=baremetal_mocks \
		-copyright_file=./hack/boilerplate/boilerplate.generatego.txt \
		ManagerFactoryInterface

.PHONY: generate-go-conversions
generate-go-conversions: $(CONTROLLER_GEN) $(CONVERSION_GEN) ## Runs Go related generate targets
	cd $(APIS_DIR) && $(CONVERSION_GEN) \
		--output-file=zz_generated.conversion.go \
		--go-header-file=../hack/boilerplate/boilerplate.generatego.txt \
		./v1beta1

.PHONY: generate-manifests
generate-manifests: $(CONTROLLER_GEN) ## Generate manifests e.g. CRD, RBAC etc.
	$(CONTROLLER_GEN) \
		paths=./ \
		paths=./api/... \
		paths=./controllers/... \
		paths=./internal/webhooks/... \
		crd:crdVersions=v1 \
		rbac:roleName=manager-role \
		output:crd:dir=$(CRD_ROOT) \
		output:rbac:dir=$(RBAC_ROOT) \
		output:webhook:dir=$(WEBHOOK_ROOT) \
		webhook

.PHONY: generate-api-docs
generate-api-docs: $(CRDOC) ## Generate the API reference documentation from the CRDs
	CRDOC=$(CRDOC) CRD_ROOT=$(CRD_ROOT) ./hack/gen-api-docs.sh

.PHONY: generate-manifests-test-extension
generate-manifests-test-extension: $(CONTROLLER_GEN) ## Generate manifests e.g. RBAC for test-extension provider
	$(CONTROLLER_GEN) \
		paths=./test/extension/... \
		output:rbac:dir=./test/extension/config/rbac \
		rbac:roleName=manager-role

.PHONY: generate-examples
generate-examples: $(KUSTOMIZE) clean-examples ## Generate examples configurations to run a cluster.
	./examples/generate.sh

.PHONY: generate-examples-clusterclass
generate-examples-clusterclass: $(KUSTOMIZE) clean-examples ## Generate examples configurations to run a cluster.
	CLUSTER_TOPOLOGY=true ./examples/generate.sh

## --------------------------------------
## Docker
## --------------------------------------
##@ docker buils:
.PHONY: docker-build
docker-build: ## Build the docker image for controller-manager
	docker build --network=host --pull \
	--platform linux/$(ARCH) . -t $(CONTROLLER_IMG)-$(ARCH):$(TAG)
	MANIFEST_IMG=$(CONTROLLER_IMG)-$(ARCH) MANIFEST_TAG=$(TAG) $(MAKE) set-manifest-image
	$(MAKE) set-manifest-pull-policy

.PHONY: docker-build-debug
docker-build-debug: ## Build the docker image for controller-manager with debug info
	docker build --network=host --pull \
	--build-arg LDFLAGS="-extldflags=-static" \
	--platform linux/$(ARCH) . -t $(CONTROLLER_IMG)-$(ARCH):$(TAG)
	MANIFEST_IMG=$(CONTROLLER_IMG)-$(ARCH) MANIFEST_TAG=$(TAG) $(MAKE) set-manifest-image
	$(MAKE) set-manifest-pull-policy

.PHONY: docker-build-e2e
docker-build-e2e: ## Build the CAPM3 controller image for e2e tests (loaded into the kind mgmt cluster by the test framework)
	DOCKER_BUILDKIT=1 docker build --network=host \
	--platform linux/$(ARCH) . -t $(CONTROLLER_IMG):$(E2E_TAG)

.PHONY: docker-build-fkas
# Allow overriding this by setting CONTAINER_RUNTIME var
CONTAINER_RUNTIME := $(if $(CONTAINER_RUNTIME),$(CONTAINER_RUNTIME),docker)
export CONTAINER_RUNTIME

docker-build-fkas:
	$(CONTAINER_RUNTIME) build --platform linux/$(ARCH) \
	-f $(FAKE_APISERVER_DIR)/Dockerfile \
	-t "quay.io/metal3-io/metal3-fkas:$(FKAS_TAG)" .

.PHONY: docker-build-test-extension
docker-build-test-extension: ## Build the docker image for test extension
	$(CONTAINER_RUNTIME) build --network=host --pull \
	--build-arg TARGETOS=linux \
	--build-arg TARGETARCH=$(ARCH) \
	-f test/extension/Dockerfile \
	-t $(TEST_EXTENSION_IMG) .

## --------------------------------------
## Docker — All ARCH
## --------------------------------------

.PHONY: docker-build-all ## Build all the architecture docker images
docker-build-all: $(addprefix docker-build-,$(ALL_ARCH))

docker-build-%:
	$(MAKE) ARCH=$* docker-build

# Optional image digest (e.g. sha256:abc...). When set, set-manifest-image pins the
# manager image by digest. Empty by default so local/dev builds keep using tags.
MANIFEST_DIGEST ?=
MANIFEST_IMAGE_REF = $(MANIFEST_IMG):$(MANIFEST_TAG)$(if $(MANIFEST_DIGEST),@$(MANIFEST_DIGEST),)

.PHONY: set-manifest-image
set-manifest-image:
	$(info Updating kustomize image patch file for manager resource -> $(MANIFEST_IMAGE_REF))
	sed -i'' -e 's|image: .*|image: \"'"$(MANIFEST_IMAGE_REF)"'\"|' ./config/default/capm3/manager_image_patch.yaml

.PHONY: set-manifest-image-test-extension
set-manifest-image-test-extension:
	$(info Updating kustomize image patch file for test extension)
	sed -i'' -e 's@image: .*@image: \"'"${TEST_EXTENSION_IMG}"'\"@' ./test/extension/config/default/manager_image_patch.yaml

.PHONY: set-manifest-pull-policy
set-manifest-pull-policy:
	$(info Updating kustomize pull policy file for manager resource)
	sed -i'' -e 's@imagePullPolicy: .*@imagePullPolicy: '"$(PULL_POLICY)"'@' ./config/default/capm3/manager_pull_policy_patch.yaml
## --------------------------------------
## Deploying
## --------------------------------------

# Deploy the BaremetalHost CRDs
deploy-bmo-crd:
	kubectl apply -f examples/metal3crds/metal3.io_baremetalhosts.yaml

# Deploy the BaremetalHost resources (for testing purposes only)
deploy-bmo-crs:
	kubectl apply -f "${METAL3_BMH_CRS}"

# Deploy controller in the configured Kubernetes cluster in ~/.kube/config
deploy: generate-examples
	kubectl apply -f examples/_out/cert-manager.yaml
	kubectl wait --for=condition=Available --timeout=300s -n cert-manager deployment cert-manager
	kubectl wait --for=condition=Available --timeout=300s -n cert-manager deployment cert-manager-cainjector
	kubectl wait --for=condition=Available --timeout=300s -n cert-manager deployment cert-manager-webhook
	kubectl apply -f examples/_out/provider-components.yaml
	kubectl apply -f examples/_out/metal3crds.yaml

deploy-clusterclass: generate-examples-clusterclass
	kubectl apply -f examples/_out/cert-manager.yaml
	kubectl wait --for=condition=Available --timeout=300s -n cert-manager deployment cert-manager
	kubectl wait --for=condition=Available --timeout=300s -n cert-manager deployment cert-manager-cainjector
	kubectl wait --for=condition=Available --timeout=300s -n cert-manager deployment cert-manager-webhook
	kubectl apply -f examples/_out/provider-components.yaml
	kubectl apply -f examples/_out/metal3crds.yaml

deploy-examples:
	kubectl apply -f ./examples/_out/metal3plane.yaml
	kubectl apply -f ./examples/_out/cluster.yaml
	kubectl apply -f ./examples/_out/machinedeployment.yaml
	kubectl apply -f ./examples/_out/controlplane.yaml

deploy-examples-clusterclass:
	kubectl apply -f ./examples/_out/metal3plane.yaml
	kubectl apply -f ./examples/_out/clusterclass.yaml
	kubectl apply -f ./examples/_out/cluster.yaml

delete-examples:
	kubectl delete -f ./examples/_out/machinedeployment.yaml || true
	kubectl delete -f ./examples/_out/controlplane.yaml || true
	kubectl delete -f ./examples/_out/cluster.yaml || true
	kubectl delete -f ./examples/_out/metal3plane.yaml || true

delete-examples-clusterclass:
	kubectl delete -f ./examples/_out/cluster.yaml || true
	kubectl delete -f ./examples/_out/clusterclass.yaml || true
	kubectl delete -f ./examples/_out/metal3plane.yaml || true

## --------------------------------------
## Release
## --------------------------------------
##@ release:

## latest git tag for the commit, e.g., v1.7.0
RELEASE_TAG ?= $(shell git describe --abbrev=0 2>/dev/null)
ifneq (,$(findstring -,$(RELEASE_TAG)))
    PRE_RELEASE=true
endif
# the previous release tag, e.g., v1.7.0, excluding pre-release tags
PREVIOUS_TAG ?= $(shell git tag -l | grep -E "^v[0-9]+\.[0-9]+\.[0-9]+" | sort -V | grep -B1 $(RELEASE_TAG) | grep -E "^v[0-9]+\.[0-9]+\.[0-9]+$$" | head -n 1 2>/dev/null)
RELEASE_DIR := out
RELEASE_NOTES_DIR := releasenotes
TEST_EXTENSION_MANIFESTS_DIR := out/runtime-extension-test-extension

$(RELEASE_DIR):
	mkdir -p $(RELEASE_DIR)/

$(RELEASE_NOTES_DIR):
	mkdir -p $(RELEASE_NOTES_DIR)/

.PHONY: release-manifests
release-manifests: $(KUSTOMIZE) $(RELEASE_DIR) ## Builds the manifests to publish with a release
	$(KUSTOMIZE) build config/default > $(RELEASE_DIR)/infrastructure-components.yaml
	cp metadata.yaml $(RELEASE_DIR)/metadata.yaml
	cp examples/clusterctl-templates/clusterctl-cluster.yaml $(RELEASE_DIR)/cluster-template.yaml
	cp examples/clusterctl-templates/example_variables.rc $(RELEASE_DIR)/example_variables.rc

.PHONY: test-extension-manifests
test-extension-manifests: $(KUSTOMIZE) $(RELEASE_DIR) ## Builds the runtime extension manifests for development
	mkdir -p $(TEST_EXTENSION_MANIFESTS_DIR)
	$(KUSTOMIZE) build test/extension/config/default > $(TEST_EXTENSION_MANIFESTS_DIR)/components.yaml
	cp metadata.yaml $(TEST_EXTENSION_MANIFESTS_DIR)/metadata.yaml

.PHONY: release-notes
release-notes: $(RELEASE_NOTES_DIR) $(TOOLS_DIR)/go.mod ## Generates release notes for the given tag
	@echo "Generating release notes for $(RELEASE_TAG)..."
	@cd $(TOOLS_DIR) && $(GO) build -tags=tools -o $(BIN_DIR)/release ./release
	@$(TOOLS_BIN_DIR)/release --releaseTag="$(RELEASE_TAG)" --githubToken="$${GITHUB_TOKEN}" > $(RELEASE_NOTES_DIR)/$(RELEASE_TAG).md
	@echo "Release notes written to $(realpath $(RELEASE_NOTES_DIR))/$(RELEASE_TAG).md"

.PHONY: release
release:
	@if [ -z "${RELEASE_TAG}" ]; then echo "RELEASE_TAG is not set"; exit 1; fi
	@if ! [ -z "$$(git status --porcelain)" ]; then echo "You have uncommitted changes"; exit 1; fi
	git checkout "${RELEASE_TAG}"
	MANIFEST_IMG=$(CONTROLLER_IMG) MANIFEST_TAG=$(RELEASE_TAG) MANIFEST_DIGEST=$(MANIFEST_DIGEST) $(MAKE) set-manifest-image
	$(MAKE) release-manifests
	$(MAKE) release-notes

.PHONY: verify-release-image-digest
verify-release-image-digest: ## Fail if the released manifest is not pinned by digest
	@grep -qE 'image: .*@sha256:[0-9a-f]{64}' $(RELEASE_DIR)/infrastructure-components.yaml \
		|| { echo "manager image in $(RELEASE_DIR)/infrastructure-components.yaml is not digest-pinned"; exit 1; }

## --------------------------------------
## Tilt / Kind
## --------------------------------------

.PHONY: kind-create
kind-create: ## create capm3 kind cluster if needed
	./hack/kind_with_registry.sh

.PHONY: tilt-settings
tilt-settings:
	./hack/gen_tilt_settings.sh

.PHONY: tilt-settings-clusterclass
tilt-settings-clusterclass:
	CLUSTER_TOPOLOGY=true ./hack/gen_tilt_settings.sh

.PHONY: tilt-up
tilt-up: $(ENVSUBST) $(KUSTOMIZE) kind-create ## start tilt and build kind cluster if needed
	$(MAKE) deploy-bmo-crd
	tilt up

.PHONY: delete-cluster
delete-cluster: delete-workload-cluster  ## Deletes the example kind cluster "capm3"
	kind delete cluster --name=capm3

.PHONY: kind-reset
kind-reset: ## Destroys the "capm3" kind cluster.
	kind delete cluster --name=capm3 || true

## --------------------------------------
## Cleanup / Verification
## --------------------------------------
##@ clean:

.PHONY: clean
clean: ## Remove all generated files
	$(MAKE) clean-bin
	$(MAKE) clean-temporary
	$(MAKE) clean-e2e

.PHONY: clean-bin
clean-bin: ## Remove all generated binaries
	rm -rf bin
	rm -rf hack/tools/bin

.PHONY: clean-temporary
clean-temporary: ## Remove all temporary files and folders
	rm -f minikube.kubeconfig
	rm -f kubeconfig

.PHONY: clean-release
clean-release: ## Remove the release folder
	rm -rf $(RELEASE_DIR)

.PHONY: clean-examples
clean-examples: ## Remove all the temporary files generated in the examples folder
	rm -rf examples/_out/
	rm -f examples/provider-components/provider-components-*.yaml

.PHONY: clean-generated-deepcopy
clean-generated-deepcopy: ## Remove files generated by conversion-gen from the mentioned dirs. Example SRC_DIRS="./api/v1beta1"
	(IFS=','; for i in $(SRC_DIRS); do find $$i -type f -name 'zz_generated.deepcopy*' -exec rm -f {} \;; done)

.PHONY: clean-generated-conversions
clean-generated-conversions: ## Remove files generated by conversion-gen from the mentioned dirs. Example SRC_DIRS="./api/v1beta1"
	(IFS=','; for i in $(SRC_DIRS); do find $$i -type f -name 'zz_generated.conversion*' -exec rm -f {} \;; done)

clean-e2e: ## Clean up e2e artifacts, kind clusters, and leftover resources
	rm -rf $(E2E_OUT_DIR)
	# Prefer vbmctl's own teardown: it removes exactly what "vbmctl create bml"
	# created (VMs, networks, pool, veth pairs, containers). Only usable when a
	# prior e2e run left the binary and generated config behind; the explicit
	# virsh/docker commands below remain as a fallback so this target still
	# recovers a dirty environment on a fresh checkout.
	# Run under sudo to match 'vbmctl create bml' (setup-bml.sh): teardown needs
	# CAP_NET_ADMIN to remove the veth pairs, which the virsh/docker fallback does
	# not cover.
	@if [ -x "$(ROOT_DIR)/_out/bin/vbmctl" ] && [ -f "$(ROOT_DIR)/_out/vbmctl.yaml" ]; then \
		echo "Tearing down bare metal lab with 'vbmctl delete bml'..."; \
		sudo "$(ROOT_DIR)/_out/bin/vbmctl" -c "$(ROOT_DIR)/_out/vbmctl.yaml" delete bml || true; \
	fi
	# Destroy leftover VMs
	@for vm in $$(sudo virsh list --all --name 2>/dev/null | grep -E '^node-[0-9]+$$' || true); do \
		sudo virsh destroy $$vm 2>/dev/null || true; \
		sudo virsh undefine $$vm --nvram 2>/dev/null || true; \
	done
	# Remove libvirt pool and networks
	sudo virsh pool-destroy capm3-e2e 2>/dev/null || true
	sudo virsh pool-undefine capm3-e2e 2>/dev/null || true
	sudo virsh net-destroy $(PROVISIONING_NETWORK_NAME) 2>/dev/null || true
	sudo virsh net-undefine $(PROVISIONING_NETWORK_NAME) 2>/dev/null || true
	sudo virsh net-destroy $(EXTERNAL_NETWORK_NAME) 2>/dev/null || true
	sudo virsh net-undefine $(EXTERNAL_NETWORK_NAME) 2>/dev/null || true
	# Remove leftover libvirt pool storage directory
	sudo rm -rf $(LIBVIRT_POOL_PATH)
	# Remove vbmctl containers
	docker rm -f vbmctl-image-server-e2e vbmctl-sushy-tools-e2e vbmctl-sushy-tools 2>/dev/null || true
	# Remove the fake-ipa container used by the scalability (fake) scenario
	docker rm -f fake-ipa 2>/dev/null || true
	# Delete the management kind cluster created by this test suite only; do not
	# touch other kind clusters that may be running on the host.
	@if command -v kind &> /dev/null; then \
		echo "Deleting management kind cluster: $(MANAGEMENT_CLUSTER_NAME)"; \
		kind delete cluster --name="$(MANAGEMENT_CLUSTER_NAME)" || true; \
	fi
	# Force-remove any leftover node containers from this cluster. These can
	# linger after an interrupted run even when "kind get clusters" no longer
	# lists the cluster, causing "node(s) already exist for a cluster" on the
	# next run.
	@for node in $$(docker ps -aq --filter "label=io.x-k8s.kind.cluster=$(MANAGEMENT_CLUSTER_NAME)" 2>/dev/null); do \
		docker rm -f "$$node" 2>/dev/null || true; \
	done
	# Remove leftover kubeconfig files
	rm -f /tmp/e2e-kind*
	# Remove leftover docker network
	docker network rm kind 2>/dev/null || true
	# Restore the tracked bmo-deployment/ironic-standalone-operator overlay
	# files mutated in place by ci-e2e.sh (envsubst substitution, generated
	# credentials/certs, kustomize image patches) from the snapshot taken
	# before the run, rather than reverting with "git checkout" which would
	# also discard unrelated uncommitted developer changes.
	@if [ -d "$(ROOT_DIR)/_out/e2e-data-backup" ]; then \
		echo "Restoring e2e data overlays from snapshot..."; \
		cp -a "$(ROOT_DIR)/_out/e2e-data-backup/bmo-deployment/." "$(ROOT_DIR)/test/e2e/data/bmo-deployment/"; \
		cp -a "$(ROOT_DIR)/_out/e2e-data-backup/ironic-standalone-operator/." "$(ROOT_DIR)/test/e2e/data/ironic-standalone-operator/"; \
		cp -a "$(ROOT_DIR)/_out/e2e-data-backup/infrastructure-metal3-overlays-main/." "$(ROOT_DIR)/test/e2e/data/infrastructure-metal3/overlays/main/"; \
	fi
	# Clean artifacts and temp files
	rm -rf $(ROOT_DIR)/_out $(ROOT_DIR)/_artifacts /tmp/cni.yaml /tmp/target_cluster_logs /tmp/source_cluster_logs /tmp/manifests

.PHONY: verify
verify: verify-boilerplate verify-modules

.PHONY: verify-boilerplate
verify-boilerplate:
	./hack/verify-boilerplate.sh

.PHONY: verify-modules
verify-modules: modules
	@if !(git diff --quiet HEAD -- go.sum go.mod hack/tools/go.mod hack/tools/go.sum \
		hack/fake-apiserver/go.mod hack/fake-apiserver/go.sum); then \
		echo "go module files are out of date"; exit 1; \
	fi

##@ helpers:
go-version: ## Print the go version we use to compile our binaries and images
	@echo $(GO_VERSION)
