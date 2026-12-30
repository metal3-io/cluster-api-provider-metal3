# E2E testing

This doc gives short instructions how to run e2e tests. For the developing e2e
tests, please refer to
[Developing E2E tests](https://cluster-api.sigs.k8s.io/developer/core/e2e).

For an explanation of how the e2e test environment wires up networking, see
[E2E test networking](e2e-networking.md).

## Prerequisites

1. Make sure that `make` is available

   To install make:

   - Ubuntu

   ```sh
   sudo apt install build-essential
   ```

   - Centos

   ```sh
   sudo yum groupinstall "Development Tools"
   ```

1. Make sure that 'docker run' works without sudo, you can check it with

   ```sh
   docker ps
   ```

   Else add the user to `docker` group:

   ```sh
   sudo groupadd docker && sudo usermod -aG docker $USER && newgrp docker
   ```

1. Make sure `libvirt` is installed, running, and accessible without sudo.

   The tests provision virtual bare metal hosts through `libvirt`, so the
   `libvirtd` service must be running and your user must be able to reach the
   libvirt socket. Ensure the service is enabled:

   ```sh
   sudo systemctl enable --now libvirtd
   ```

   Then add your user to the `libvirt` group (use `libvirtd` on older
   distributions) and start a new login session so the change takes effect:

   ```sh
   sudo usermod -aG libvirt $USER && newgrp libvirt
   ```

   You can verify access with:

   ```sh
   virsh -c qemu:///system list
   ```

## Running

The whole e2e test suite is very big and it is not recommended to run whole
suite at a time. You can easily choose the test you want to run or skip by
using`GINKGO_FOCUS` and `GINKGO_SKIP`.
For example following will run integration test:

```sh
export GINKGO_FOCUS=integration
make test-e2e
```

Below are the tests that you can use with `GINKGO_FOCUS` and `GINKGO_SKIP`

- features
   - ip-reuse
   - healthcheck
   - remediation
   - pivoting
   - failure-domain
- k8s-upgrade
- k8s-upgrade-n3
- k8s-conformance
- clusterctl-upgrade
- scalability
- integration
- basic
- capi-md-tests
- in-place-upgrade

You can combine both `GINKGO_FOCUS` and `GINKGO_SKIP` to run multiple tests
according to your requirements. For example following will run ip-reuse and
pivoting tests:

```sh
export GINKGO_FOCUS=features
export GINKGO_SKIP=healthcheck remediation
make test-e2e
```

### Testing against CAPI nightly builds

Cluster API publishes nightly versions of the project components’ manifests from
the main branch. If you want to run tests against the nightly builds you can set:

```sh
export CAPI_NIGHTLY_BUILD=true
```

The used build is from the previous day.

## Cleanup

After a finished test, cleanup is performed automatically. If the test setup
failed or the test was interrupted, you can perform cleanup manually:

```sh
make clean -C /opt/metal3-dev-env/metal3-dev-env/
sudo rm -rf /opt/metal3-dev-env/
```

## Environment Variables

The e2e tests use the following Kubernetes version variables:

| Variable | Purpose | Example | Used In |
|----------|---------|---------|---------|
| `KUBERNETES_VERSION` | Latest/target Kubernetes version | v1.38.0 | All tests |
| `KUBERNETES_VERSION_UPGRADE_FROM` | Starting version for minor upgrades | v1.37.2 | k8s-upgrade, ip-reuse, scalability |
| `KUBERNETES_VERSION_PATCH_TO` | Target version for patch upgrades | v1.37.2 | node-reuse (patch upgrade tests) |
| `KUBERNETES_N0_VERSION` | Starting version for N+3 upgrade | v1.35.6 | k8s-upgrade-n3 |
| `KUBERNETES_N1_VERSION` | N+1 version for N+3 upgrade | v1.36.2 | k8s-upgrade-n3 |
| `KUBERNETES_N2_VERSION` | N+2 version for N+3 upgrade | v1.37.2 | k8s-upgrade-n3 |
| `KUBERNETES_N3_VERSION` | N+3 target version for N+3 upgrade | v1.38.0 | k8s-upgrade-n3 |

**Note:** KUBERNETES_VERSION_PATCH_TO is
used only in node reuse test, we do this upgrade to make rollout happen to test
node-reuse feature, we are not testing k8s upgrade here, so what version of k8s
we are using for this upgrade is not important, as long as it is a patch
upgrade and it triggers the rollout. Why we are doing patch upgrade and not
minor please check this PR:
<https://github.com/metal3-io/cluster-api-provider-metal3/pull/2212>,
In short it is to make the test bit more efficient.

## Included tests

The e2e tests currently include seven different sets:

1. Pivoting based feature tests
1. Remediation based feature tests
1. clusterctl upgrade tests
1. K8s upgrade tests
1. K8s conformance tests
1. CAPI MachineDeployment tests
1. In place upgrade test

### Pivoting based feature tests

Because these tests run mainly in the target cluster,
they are dependent on the pivoting test and need to run in the following
order:

- Pivoting
- Certificate rotation
- Node reuse
- Re-pivoting

However, in case we need to run them in the bootstrap cluster pivoting and
re-pivoting should be ignored.

### Remediation based feature tests

Independent from the previous tests and can run independently includes:

- Remediation
- Inspection¹
- Metal3Remediation

¹ Inspection is actually run
[in the middle of the remediation test](https://github.com/metal3-io/cluster-api-provider-metal3/blob/8d08f375de93a793f839b42b5ec40e6bebf98664/test/e2e/remediation_test.go#L108)
for practical reasons at the moment.

The bootstrap cluster is first launched using
[metal3-dev-env](https://github.com/metal3-io/metal3-dev-env). The remediation,
inspection and Metal3Remediation tests are then run with the controllers still
in the bootstrap cluster either before pivoting or after re-pivoting.

See [Remediation based e2e tests](e2e-remediation-based-tests.md) for the
sequence of events in each of these tests.

### clusterctl upgrade tests

- Upgrade BMO
- Upgrade Ironic
- Upgrade CAPI/CAPM3

| tests          | CAPM3 from             | CAPM3 to  | CAPI from             | CAPI to         |
| ---------------| ---------------------- | --------- | --------------------- |---------------- |
| v1.14=>current | v1.14 latest patch     | main      | v1.14 latest patch    | latest release  |
| v1.13=>current | v1.13 latest patch     | main      | v1.13 latest patch    | latest release  |

### K8s upgrade tests

Kubernetes version upgrade in target nodes. We run latest version
upgrade in k8s-upgrade tests for main branch and one kubernetes upgrade
version for each release branch. When a new Kubernetes minor release is
available, we will try to support it in an upcoming CAPM3 patch release
(only in the latest supported CAPM3 minor release).

For example:

Main branch k8s-upgrade tests:

- `v1.37` => `v1.38`

Release 1.15 branch k8s-ugprade test:

- `v1.37` => `v1.38`

Release 1.14 branch k8s-ugprade test:

- v1.36 => v1.37

Release 1.13 branch k8s-upgrade test:

- `v1.35` => `v1.36`

Release 1.12 branch k8s-upgrade test:

- `v1.34` => `v1.35`

When Kubernetes 1.39 is released, k8s-upgrade `v1.38` => `v1.39` will be
supported in latest release branch and main branch.

### K8s N+3 upgrade tests

Kubernetes N+3(v1.38) version upgrade in target control plane nodes.
We start the test with version N(v1.35) and gradually upgrade the
target cluster control plane one by one for main branch. We are
excluding the worker node upgrade and keep it to initial N version.
When a new Kubernetes minor release is available, we will try to support
it in main branch. This will have a check on weekly basis.

```sh
export GINKGO_FOCUS=k8s-upgrade-n3
```

Main branch k8s-upgrade-n3 tests:

- `v1.35` => `v1.36`
- `v1.36` => `v1.37`
- `v1.37` => `v1.38`

When Kubernetes 1.39 is released, k8s-upgrade-n3 test will be updated accordingly.

### Test matrix for n+3 k8s upgrade version

Kubernetes n+3 e2e test uses the following Kubernetes versions for n+3 upgrade control
planes:

<!-- markdownlint-disable MD013 -->
| KUBERNETES_N0_VERSION | KUBERNETES_N1_VERSION | KUBERNETES_N2_VERSION | KUBERNETES_N3_VERSION |
| --------------------- | --------------------- | --------------------- | --------------------- |
|        1.35.6         |        1.36.2         |       1.37.2          |        v1.38.0        |
<!-- markdownlint-enable MD013 -->

### K8s conformance tests

The conformance tests are a subset of Kubernetes' E2E test set. The standard set
of conformance tests includes those defined by the [Conformance] tag in the
[kubernetes e2e suite](https://github.com/kubernetes/kubernetes/blob/master/test/conformance/testdata/conformance.yaml).
Refer to [Conformance Tests per Release](https://github.com/cncf/k8s-conformance/blob/master/docs/README.md)
for more information on which tests are required for each Kubernetes release.

### CAPI MachineDeployment tests

Includes the following MachineDeployment tests adopted from the Cluster API's
e2e tests:

- [MachineDeployment rolling upgrades](https://github.com/kubernetes-sigs/cluster-api/blob/main/test/e2e/kcp_md_rollout.go)
- [MachineDeployment scale](https://github.com/kubernetes-sigs/cluster-api/blob/main/test/e2e/md_scale.go)

### In place upgrade test

The in-place upgrade test upgrades Kubernetes on existing cluster nodes
(control plane) without reprovisioning or restarting machines. This approach
upgrades the Kubernetes components directly on running nodes via SSH, avoiding
the time and resource overhead of machine replacement.

The test leverages CAPI's Runtime SDK and the experimental
`EXP_IN_PLACE_UPDATES` feature gate to intercept machine update operations.
A runtime extension server implements the necessary hooks
(`DoCanUpdateMachine`, `DoCanUpdateMachineSet`, `DoUpdateMachine`) to perform
the actual upgrade via SSH.
See [test/extension/handlers/inplaceupdate/handlers.go](../test/extension/handlers/inplaceupdate/handlers.go)
for the detailed implementation.

**How the extension is deployed:**

`scripts/ci-e2e.sh` builds the extension image from this tree, points
[test/extension/config/default](../test/extension/config/default) at it, and the
test framework loads it into the kind management cluster. The extension is
declared as the `test-extension` `RuntimeExtensionProvider` in
`test/e2e/config/e2e_conf.yaml` and, only when `GINKGO_FOCUS=in-place-upgrade`,
installed by `clusterctl init` together with the other providers. Right before
that init, the `test-extension-system` namespace and the `ssh-key` secret are
created. The secret carries a temporary ed25519 private key that the suite
generates in memory. The secret is mounted at `/home/nonroot/.ssh/id_rsa` in
the extension pod. The test gives the matching public key to the cluster
template as `IN_PLACE_UPGRADE_SSH_PUB_KEY`. The KCP of the `main` templates
puts this key into `kubeadmConfigSpec.users` next to `SSH_PUB_KEY_CONTENT`, so
the nodes get both keys at creation time. For the other tests,
`scripts/environment.sh` sets `IN_PLACE_UPGRADE_SSH_PUB_KEY` to
`SSH_PUB_KEY_CONTENT`. The test then applies the `ExtensionConfig` so CAPI
discovers the hooks.

**Handling version-managed KubeadmConfig changes:**

When the `CanUpdateMachine`/`CanUpdateMachineSet` hooks are called, the extension
declares which fields it can reconcile in-place by mutating the current object to
match the desired object. Any diff that remains between the (patched) current and
the desired objects causes KubeadmControlPlane (KCP) to fall back to a rolling
update (machine replacement) instead of an in-place upgrade.

Besides `Machine.spec.version`, a Kubernetes upgrade also changes
`KubeadmConfig.spec.clusterConfiguration.featureGates`, because KCP
automatically manages version-dependent kubeadm feature gates. For example, KCP
injects the `ControlPlaneKubeletLocalMode` feature gate for versions where it is
not yet enabled by default and removes it once the feature graduates (as happens
when upgrading from v1.35 to v1.36). The extension must therefore declare that it
can update `ClusterConfiguration.FeatureGates` in-place; otherwise the leftover
`featureGates` diff would trigger an unwanted rollout and the test would fail its
"machine UID must not change" assertion. This is handled by
`canUpdateKubeadmConfigSpec` in the handler.

**Test flow:**

1. Test starts 5 bmh, 3 CP nodes and 0 worker node
1. Get uids of machines before upgrade
1. Upgrades Kubernetes
1. Waits for control plane nodes to upgrade
1. Check uids of upgraded CP machines with before upgrade uids to check
   in-place upgrade
1. Scales CP machines from 3→5 to validate new node uses the new image.
1. Verifies all machines are running with the new version

**Note:** Currently, the SSH-based upgrade implementation is only available
for CentOS. The test runs exclusively with the CentOS flavor.

### Failure domain test

Failure domains are a control-plane feature: `KubeadmControlPlane` spreads
control plane machines across the domains declared in
`Metal3Cluster.spec.failureDomains`, and CAPM3's `pickHost` selects a
`BareMetalHost` whose `infrastructure.cluster.x-k8s.io/failure-domain` label
matches the machine's requested domain (`Metal3Machine.spec.failureDomain`).
If no matching host is available, it falls back to any other available host.

The test provisions a control-plane-only cluster (3 replicas, 0 workers) and,
before provisioning, labels three available BMHs `fd-1`, `fd-2` and `fd-3`. Only
`fd-1` and `fd-2` are declared; `fd-3` is the fallback target. With 3 replicas
across 2 declared domains, one domain is requested twice, so the extra machine
finds its domain full and must fall back onto `fd-3`.

It then verifies:

1. **Propagation** — the declared domains appear in `Metal3Cluster.status` and
   `Cluster.status`, equal to exactly `{fd-1, fd-2}`.
1. **Same-domain placement** — the machine on the `fd-1` host requested `fd-1`,
   and the machine on the `fd-2` host requested `fd-2` (pairing the host's
   `consumerRef` with the consuming `Metal3Machine.spec.failureDomain`).
1. **Fallback placement** — the `fd-3` host is consumed by a machine that
   requested a declared domain whose host was already taken.

The fallback target must be deterministic, which requires exactly three
selectable hosts. A spare available host could absorb the fallback machine
instead of `fd-3`. The spec runs in the shared `features` bucket, where the
environment provisions more than three BMHs, so it marks every extra host with
the `capm3.metal3.io/unhealthy` annotation to take it out of CAPM3's host
selection. That leaves `fd-3` as the only host the fallback machine can land on.
The spec runs as part of `GINKGO_FOCUS=features` (which provisions the
environment); its `failure-domain` label can be passed to `GINKGO_SKIP` to leave
it out of a features run. On completion a `DeferCleanup` removes the labels and
unhealthy annotation it added, so the remaining features specs see a clean,
fully selectable host pool.

## Guidelines to follow when adding new E2E tests

- Tests should be defined in a new file and separate test spec, unless the new
  test depends on existing tests.
- Tests are categorized with a custom label that can be used to filter a set of
  E2E tests to be run. To run a subset of tests, a combination of either one or
  both of the `GINKGO_FOCUS` and `GINKGO_SKIP` env variables can be set. The
  labels are defined in the description of the `Describe` container between
  `[]`, for example:
   - `[clusterctl-upgrade]` => runs only existing upgrade tests including CAPI,
CAPM3, Ironic and Baremetal Operator.
   - `[remediation]` => runs only remediation and inspection tests.
   - `[k8s-upgrade]` => runs only k8s upgrade tests.

For instance, to skip the upgrade E2E tests set `GINKGO_SKIP="[upgrade]"`

`GINKGO_FOCUS` and `GINKGO_SKIP` are defined in the Makefile, and should be
initialized in the CI JJBs to select the target e2e tests.

### Note on BMO and Ironic upgrade

Both Ironic and BMO upgrade tests currently only check that a new version can be
rolled out (by going from `latest` to `main`). However, they do not actually
upgrade from some older release to a newer since they are not yet integrated
with the e2e upgrade test. The idea is to move them to the e2e upgrade test and
then upgrade Ironic and BMO together with CAPM3 from the previous minor release
to the latest.

### Test matrix for k8s version

Current e2e tests use the following Kubernetes versions for source and target
clusters:

| tests               | bootstrap cluster | metal3 cluster init | metal3 cluster final |
| ------------------- | ----------------- | --------------------| -------------------- |
| integration         | v1.38.0           | v1.38.0             | x                    |
| remediation         | v1.38.0           | v1.38.0             | x                    |
| pivot based feature | v1.38.0           | v1.38.0             | v1.38.0              |
| upgrade             | v1.38.0           | v1.38.0             | v1.38.0              |
