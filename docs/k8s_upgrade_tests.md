# K8s Upgrade Tests

The tests upgrade Kubernetes from one version to a newer version,
updating the control plane and, depending on the test, the worker
nodes.

There are 3 upgrade tests available:

- `upgrade_kubernetes_test` upgrades both control plane and worker
  nodes by replacing machines.
- `upgrade_kubernetes_n3_test` upgrades the control plane through
  three consecutive minor versions.
- `k8s_in_place_upgrade_test` upgrades the control plane in place,
  without replacing machines.

| Variable               | Value                                        |
| ---------------------- | -------------------------------------------- |
| `kubernetesVersion`    | Initial Kubernetes version                   |
| `upgradedK8sVersion`   | Target Kubernetes version                    |
| `numberOfControlplane` | 3                                            |
| `numberOfWorkers`      | 1 (0 for `in-place-upgrade` via `ci-e2e.sh`) |

`kubernetesVersion` is `KUBERNETES_VERSION_UPGRADE_FROM`,
`upgradedK8sVersion` is `KUBERNETES_VERSION`,
`numberOfControlplane` is `CONTROL_PLANE_MACHINE_COUNT` and
`numberOfWorkers` is `WORKER_MACHINE_COUNT`. The N+3 test uses
`KUBERNETES_N0_VERSION` to `KUBERNETES_N3_VERSION` instead.

For `in-place-upgrade`, `ci-e2e.sh` provisions 5 hosts in total, so
the control plane can later be scaled up to five replicas. The
defaults live in `test/e2e/config/e2e_conf.yaml` and
`scripts/environment.sh`.

## E2E environment setup

### Setting up the bare metal lab with vbmctl

The `ci-e2e.sh` script verifies the required tools and sources
`hack/setup-bml.sh` to create the VMs, networks, BMC emulator, and
image server through vbmctl. The Go E2E framework then creates the
kind bootstrap cluster; no `metal3-dev-env` checkout is used.

### Bootstrapping the cluster

The Go E2E suite starts a kind bootstrap cluster. It then
initializes the management cluster through clusterctl, installing
the CAPI, kubeadm control plane, CAPM3, and IPAM providers and
controllers. When `GINKGO_FOCUS` is `in-place-upgrade`, the suite
first creates the `test-extension-system` namespace and an `ssh-key`
secret from `~/.ssh/id_rsa`, which the extension uses to reach the
nodes. The `test-extension` runtime extension provider is then
installed together with the other providers.

Then configure the provisioning and external networks on the
bootstrap cluster node, install IRSO to deploy Ironic, install BMO,
and wait for Ironic to become ready.

BMH resources are generated programmatically (via `ApplyBMHs` in
`bmh_generator.go`) rather than relying on pre-generated YAML
files. Each test applies them for `NUM_NODES` hosts and waits for
them to become available.

### Finalizing the start

`ci-e2e.sh` configures image overrides and updates them if
necessary. It then runs the Go E2E upgrade test selected with
`GINKGO_FOCUS`.

For `in-place-upgrade` it also sets `CLUSTER_TOPOLOGY=true`,
`EXP_RUNTIME_SDK=true`, and `EXP_IN_PLACE_UPDATES=true`, and builds
the `test-extension` image.

## upgrade_kubernetes_test

Ginkgo label: `k8s-upgrade`.

### Initial preparation

Read the `OS` environment variable and validate the globals. Point
`clusterctlLogFolder` to a temporary folder so credentials do not
end up in the logs.

Apply BMH resources for the target cluster. Create the target
cluster with Kubernetes version `kubernetesVersion`. Provision
control plane and worker nodes with the quantities controlled by
`numberOfControlplane` and `numberOfWorkers` respectively. By
default: 3 control plane machines and 1 worker machine, resulting
in a total of 4 nodes. Also create the management cluster objects
`KubeadmControlPlane` and `MachineDeployment` to control the
control plane and worker nodes respectively.

Log the following variables:

- `kubernetesVersion`
- `upgradedK8sVersion`
- `numberOfControlplane`
- `numberOfWorkers`

Then list:

- `BareMetalHosts`
- `Metal3Machines`
- `Machines`
- `Nodes`

Then trigger the upgrade flow.

### Upgrade control plane machines

1. Get the `upgradedK8sVersion` of Kubernetes and download the
   image.
1. Create a new `Metal3MachineTemplate` for the
   `KubeadmControlPlane` and attach the new `imageURL` and
   `imageChecksum` to it.
1. Get the `KubeadmControlPlane` and start patching it. Change
   its `MachineTemplate` to the new `Metal3MachineTemplate`.
   Change its `version` to the `upgradedK8sVersion` and set
   `MaxSurge` to 0 to ensure a strict replacement-style rollout.
1. The KCP controller notices the changes and starts a rolling
   replacement of control-plane machines that no longer match
   desired state (i.e. still running `kubernetesVersion`).
1. Wait until a single BMH reaches the deprovisioning state.
1. Wait until all three control plane machines become running and
   updated with the `upgradedK8sVersion`.
1. Remove `NoSchedule` taints from the CP nodes to enable easier
   scheduling for future steps and restore `maxSurge` to 1. The
   `maxSurge` patch is retried up to 3 times, 30 seconds apart.

### Upgrade worker machines

1. Get the `MachineDeployment` object. The test fails if there is
   not exactly one.
1. Create a new `Metal3MachineTemplate` for the
   `MachineDeployment` and attach the new `imageURL` and
   `imageChecksum` to it.
1. Start patching the `MachineDeployment`. Change its
   `MachineTemplate` to the new `Metal3MachineTemplate`. Change
   its `version` to the `upgradedK8sVersion`. Set `MaxSurge` to 0
   and `maxUnavailable` to 1 to ensure a strict replacement-style
   rollout where one machine is replaced at a time.
1. The MD controller notices the changes and starts a rolling
   replacement of the worker node that no longer matches the
   desired state (i.e. still running `kubernetesVersion`).
1. Wait until a single BMH reaches the deprovisioning state, then
   wait until a single BMH reaches the provisioning state.
1. Wait for all BMHs to become provisioned.
1. Wait until the worker machine starts running with the
   `upgradedK8sVersion`.

Verify that all machines are running and their version is the
`upgradedK8sVersion`. If so, the test is successful.

## upgrade_kubernetes_n3_test

Ginkgo label: `k8s-upgrade-n3`.

This test ensures multiple minor version updates can happen
consecutively. Only the control plane is upgraded, the workers stay
on `N0`.

### N+3 initial preparation

Apply BMH resources for the target cluster. Create the target
cluster with Kubernetes version `N0` and a number of control plane
and worker nodes. Create `KubeadmControlPlane` and
`MachineDeployment` objects to control the control plane and
worker nodes.

Load Kubernetes versions `N0`, `N1`, `N2`, and `N3`. Log the
versions of the first transition (`N0` and `N1`). Then list:

- `BareMetalHosts`
- `Metal3Machines`
- `Machines`
- `Nodes`

Then trigger the upgrade flow.

### Upgrade control plane machines through N+3

Each transition uses the `UpgradeControlPlane` helper. Repeat this
process from `N0` to `N1`, from `N1` to `N2`, and from `N2` to `N3`.
Log the versions of each transition before it starts.

1. Download the image of the version being upgraded to.
1. Create a new `Metal3MachineTemplate` for the
   `KubeadmControlPlane` and attach the new `imageURL` and
   `imageChecksum` to it.
1. Patch the `KubeadmControlPlane` to point to the new template,
   setting the new Kubernetes version. Set `MaxSurge` to 0 to
   ensure a strict replacement-style rollout.
1. The KCP controller notices the changes and starts a rolling
   replacement of control-plane machines that no longer match
   desired state.
1. Wait until a single BMH reaches the deprovisioning state.
1. Wait until all control plane machines become running and
   updated with the new Kubernetes version.
1. Remove `NoSchedule` taints from the CP nodes and restore
   `maxSurge` to 1.
1. Verify that all control plane machines run the new version.

## k8s_in_place_upgrade_test

Ginkgo label: `in-place-upgrade`.

### In-place initial preparation

Apply an ExtensionConfig (from
`IN_PLACE_UPGRADE_EXTENSION_CONFIG_PATH`, falling back to
`test/extension/handlers/inplaceupdate/extensionconfig.yaml`) which
makes the extension server register the in-place hooks
`CanUpdateMachine`, `CanUpdateMachineSet`, and `UpdateMachine`.
These hooks tell CAPI to update in place.

The extension upgrades packages with `yum`, so the node image has to
be RPM based (for example CentOS). With the `ci-e2e.sh` setup there
are no workers, so `CanUpdateMachineSet` is registered but not
exercised.

Apply BMH resources for the target cluster. Create the target
cluster with Kubernetes version `kubernetesVersion` and a number of
control plane and worker nodes. Create `KubeadmControlPlane` and
`MachineDeployment` objects to control the control plane and
worker nodes.

Log `kubernetesVersion`, `upgradedK8sVersion`, and
`numberOfControlplane`. Then list:

- `BareMetalHosts`
- `Metal3Machines`
- `Machines`
- `Nodes`

Record the name and UID of every `Machine`, then trigger the upgrade
flow.

### Upgrade control plane machines in place

1. Download the image of the `upgradedK8sVersion`.
1. Create a new `Metal3MachineTemplate` for the
   `KubeadmControlPlane` and attach the new `imageURL` and
   `imageChecksum` to it.
1. Patch the `KubeadmControlPlane` to point to the new template,
   setting the `upgradedK8sVersion`. Set `MaxSurge` to 0.
1. CAPI requests the updates to be done in place. The
   `CanUpdateMachine` hook returns patch responses describing the
   fields which can be safely upgraded in place: the `Machine`
   version, the kubeadm feature gates, and the `Metal3Machine` image
   and data template. Anything else leads to a normal rolling
   update.
1. For each machine, CAPI calls the `UpdateMachine` hook. The
   extension connects to the node over SSH and starts the upgrade in
   the background, and CAPI polls the hook every 15 seconds until
   the kubelet reports the target version. On the node, the
   extension configures the Kubernetes package repository of the
   target minor version and upgrades kubeadm first. Then it runs
   `kubeadm upgrade node`, upgrades the kubelet and kubectl
   packages, reloads the systemd daemon, and restarts the kubelet
   to apply the new version.
1. Wait until all control plane machines are running with the
   `upgradedK8sVersion`.
1. Check the UID of the machines to ensure no machines have been
   replaced.
1. Scale `KubeadmControlPlane` to five replicas and wait for all
   five control-plane Machines to run the `upgradedK8sVersion`.

If all checks passed, the test is successful.

## Logging and Cleanup

Cleanup is the same for all tests. It runs after each test through
the `DumpSpecResourcesAndCleanup` function.

List:

- `BareMetalHosts`
- `Metal3Machines`
- `Machines`
- `Nodes`

Remove the `clusterctlLogFolder`. Collect the logs and manifests of
the workload, target, and bootstrap clusters, and the logs of the
vbmctl lab containers.

Dump all the resources in the spec namespace to artifacts.

Check the `skipCleanup` flag and if false, send the signal to
delete all clusters. Wait until all `Metal3Data` and
`Metal3DataClaim` objects are gone, then end the test.
`Metal3DataTemplate` objects are not waited on, because they are not
garbage collected with the cluster.

**Note:** If `skipCleanup` is set to true, the clusters are not
deleted.
