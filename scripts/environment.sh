#!/usr/bin/env bash
# File contains e2e var exports

os_check() {
  # Check OS type and version
  # shellcheck disable=SC1091
  source /etc/os-release
  export DISTRO="${ID}${VERSION_ID%.*}"
  export OS="${ID}"
  export OS_VERSION_ID=${VERSION_ID}
  export SUPPORTED_DISTROS=(centos9 rhel9 centos10 rhel10 ubuntu20 ubuntu22 ubuntu24 opensuse-leap15)

  if [[ ! "${SUPPORTED_DISTROS[*]}" =~ ${DISTRO} ]]; then
    echo "Supported OS distros for the host are: CentOS Stream 9/10, or RHEL9/10, or Ubuntu20.04/22.04/24.04, or Opensuse Leap 15"
    exit 1
  fi
}

os_check

if [[ "${OS}" == ubuntu ]]; then
  export IMAGE_OS="ubuntu"
elif [[ "${OS}" == centos ]]; then
  export IMAGE_OS="centos"
elif [[ "${OS}" == "opensuse-leap" ]]; then
  export IMAGE_OS="leap"
fi

export CONTAINER_RUNTIME="docker"
export BOOTSTRAP_CLUSTER="kind"

# Extra Ironic config injected into the Ironic CR (spec.extraConfig) via envsubst.
# Empty list by default; the scalability scenario overrides it below.
export IRONIC_EXTRA_CONFIG="${IRONIC_EXTRA_CONFIG:-[]}"

export KUBERNETES_VERSION=${KUBERNETES_VERSION:-"v1.38.0"}
export KUBERNETES_VERSION_UPGRADE_FROM=${KUBERNETES_VERSION_UPGRADE_FROM:-"v1.37.2"}

# Can be overriden from jjbs
export CAPI_VERSION=${CAPI_VERSION:-"v1beta2"}
export CAPM3_VERSION=${CAPM3_VERSION:-"v1beta2"}
export M3PATH=${M3PATH:-"${HOME}/go/src/github.com/metal3-io"}
export CAPM3_LOCAL_IMAGE="${CAPM3PATH}"

# Upgrade test environment vars and config
case "${GINKGO_FOCUS:-}" in
  # clusterctl upgrade var
  clusterctl-upgrade)
    export NUM_NODES="5"
  ;;

  # Integration test environment vars and config
  basic|integration)
    export NUM_NODES=${NUM_NODES:-"2"}
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"1"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"1"}
  ;;

  # Pivoting and remediation vars and config
  pivoting|remediation)
    export NUM_NODES="4"
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"3"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"1"}
  ;;

  # k8s-upgrade vars and config
  # 3 control plane and 2 worker nodes. The upgrade test scales the workers down
  # to 1 during the control plane upgrade and back up to 2 afterwards to validate
  # kubeadm version skew handling (a new worker joining an already-upgraded
  # control plane).
  k8s-upgrade)
    export NUM_NODES="5"
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"3"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"2"}
  ;;

  # k8s N+3 upgrade vars and config
  k8s-upgrade-n3)
    export NUM_NODES="4"
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"3"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"1"}
    export KUBERNETES_N0_VERSION=${KUBERNETES_N0_VERSION:-"v1.35.6"}
    export KUBERNETES_N1_VERSION=${KUBERNETES_N1_VERSION:-"v1.36.2"}
    export KUBERNETES_N2_VERSION=${KUBERNETES_N2_VERSION:-"v1.37.2"}
    export KUBERNETES_N3_VERSION=${KUBERNETES_N3_VERSION:-"v1.38.0"}
  ;;

  # Scalability test environment vars and config
  scalability)
    export NUM_NODES="30"
    export BMH_BATCH_SIZE=${BMH_BATCH_SIZE:-"2"}
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"1"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"0"}
    # This scenario is fully faked with fakeIPA and FKAS: the guests never boot,
    # so skip creating real libvirt VMs entirely (30 nodes would otherwise
    # allocate ~120 GiB / 60 vCPUs and exhaust the CI worker).
    export SKIP_VM_CREATION=${SKIP_VM_CREATION:-"true"}
    # fake-ipa heartbeats to Ironic over plain HTTP, so relax the agent TLS
    # requirement (OS_AGENT__REQUIRE_TLS=false). Injected into the Ironic CR
    # spec.extraConfig via envsubst; other scenarios keep the empty default.
    export IRONIC_EXTRA_CONFIG='[{group: "agent", name: "require_tls", value: "false"}]'
    # Note: Uses KUBERNETES_VERSION_UPGRADE_FROM directly now (no duplication needed)
  ;;

  # CAPI md-tests environment vars and config
  # In the md_scale_test, the MachineDeployment starts with 1 worker and is scaled up to 3,
  # so the worker machine count must be set to 3.
  capi-md-tests)
    export NUM_NODES="4"
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"1"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"3"}
  ;;

  # IPReuse feature test environment vars and config
  features)
    if [[ "${GINKGO_SKIP:-}" == "pivoting remediation" ]]; then
      export NUM_NODES="5"
      export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"3"}
      export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"2"}
    else
      export NUM_NODES=${NUM_NODES:-"4"}
      export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"3"}
      export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"1"}
    fi
  ;;

  # K8s conformance test environment vars and config
  # The test needs 6 nodes in total because the tests run in parallel on 5 worker machines:
  # https://github.com/kubernetes-sigs/cluster-api/blob/main/test/e2e/k8s_conformance.go#L104
  k8s-conformance)
    export NUM_NODES="6"
    export CONTROL_PLANE_MACHINE_COUNT=${CONTROL_PLANE_MACHINE_COUNT:-"1"}
    export WORKER_MACHINE_COUNT=${WORKER_MACHINE_COUNT:-"5"}
  ;;

  in-place-upgrade)
    export NUM_NODES="5"
    export CONTROL_PLANE_MACHINE_COUNT=3
    export WORKER_MACHINE_COUNT=0
  ;;

  *)
    # GINKGO_FOCUS always defaults to "basic" (set in ci-e2e.sh) when unset, so
    # reaching here means an unrecognized focus value — fail fast instead of
    # guessing a node count.
    echo "ERROR: unrecognized GINKGO_FOCUS='${GINKGO_FOCUS:-}'" >&2
    exit 1
  ;;
esac

echo -e "\nINFO: GINKGO_FOCUS='${GINKGO_FOCUS:-}' GINKGO_SKIP='${GINKGO_SKIP:-}'"
echo -e "INFO: NUM_NODES='${NUM_NODES:-}', CONTROL_PLANE_MACHINE_COUNT='${CONTROL_PLANE_MACHINE_COUNT:-}', WORKER_MACHINE_COUNT='${WORKER_MACHINE_COUNT:-}'\n"

# Exported to the cluster templates
# Generate user ssh key
if [[ ! -f "${HOME}/.ssh/id_rsa" ]]; then
  ssh-keygen -f "${HOME}/.ssh/id_rsa" -P ""
fi
SSH_PUB_KEY_CONTENT=$(cat "${HOME}/.ssh/id_rsa.pub")
export SSH_PUB_KEY_CONTENT
# Second authorized key in the KCP of the main templates. The in-place upgrade
# test sets it to a temporary key for its test-extension.
export IN_PLACE_UPGRADE_SSH_PUB_KEY="${IN_PLACE_UPGRADE_SSH_PUB_KEY:-${SSH_PUB_KEY_CONTENT}}"
# The host that serves provisioning images and the local e2e registry, in
# URL-host format (e.g. IPv6 surrounded by brackets).
export PROVISIONING_URL_HOST="172.22.0.1"
# Ironic provisioning VIP. Defined once and aliased: different tests and
# templates read it under either name.
export CLUSTER_PROVISIONING_IP="172.22.0.2"

# Ironic config vars
export IRONIC_DATA_DIR="${IRONIC_DATA_DIR:-/opt/metal3/ironic/}"
export IRONIC_TLS_SETUP="true"
export IRONIC_BASIC_AUTH="true"

# supported providerID formats
export PROVIDER_ID_FORMAT="metal3://{{ ds.meta_data.providerid }}"

# Enable the ClusterResourceSet feature flag
export EXP_CLUSTER_RESOURCE_SET="true"

# IRSO version
export IRSOBRANCH="release-0.13"
export IRSOCOMMIT="v0.13.0"
