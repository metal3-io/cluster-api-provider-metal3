/*
Copyright 2021 The Kubernetes Authors.
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package remote

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("Metal3 baremetal remote", func() {
	Describe("NewClusterClient", func() {

		var (
			clusterWithValidKubeConfig   *clusterv1.Cluster
			clusterWithInvalidKubeConfig *clusterv1.Cluster
			clusterWithNoKubeConfig      *clusterv1.Cluster
			validKubeConfig              string
			validSecret                  *corev1.Secret
			invalidSecret                *corev1.Secret
		)
		BeforeEach(func() {
			clusterWithValidKubeConfig = &clusterv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test1",
					Namespace: "test",
				},
			}
			clusterWithInvalidKubeConfig = &clusterv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test2-invalid",
					Namespace: "test",
				},
			}
			clusterWithNoKubeConfig = &clusterv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test3",
					Namespace: "test",
				},
			}
			validKubeConfig = `
clusters:
- cluster:
    server: https://test-cluster-api:6443
  name: test-cluster-api
contexts:
- context:
    cluster: test-cluster-api
    user: kubernetes-admin
  name: kubernetes-admin@test-cluster-api
current-context: kubernetes-admin@test-cluster-api
kind: Config
preferences: {}
users:
- name: kubernetes-admin
`
			validSecret = &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test1-kubeconfig",
					Namespace: "test",
				},
				Data: map[string][]byte{
					secret.KubeconfigDataName: []byte(validKubeConfig),
				},
			}
			invalidSecret = &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test2-invalid-kubeconfig",
					Namespace: "test",
				},
				Data: map[string][]byte{
					secret.KubeconfigDataName: []byte("Not valid!!1"),
				},
			}
		})

		It("should create a non-nil client when given valid kubeconfig", func() {
			client := fake.NewClientBuilder().WithRuntimeObjects(validSecret).Build()
			c, err := NewClusterClient(context.TODO(), client, clusterWithValidKubeConfig)
			Expect(err).ToNot(HaveOccurred())
			Expect(c).To(Not(BeNil()))
		})
		It("should error when the kubeconfig names a token file", func() {
			tokenFile := filepath.Join(GinkgoT().TempDir(), "token")
			Expect(os.WriteFile(tokenFile, []byte("token"), 0o600)).To(Succeed())
			validSecret.Data[secret.KubeconfigDataName] = []byte(validKubeConfig + "  user:\n    tokenFile: " + tokenFile + "\n")
			client := fake.NewClientBuilder().WithRuntimeObjects(validSecret).Build()
			_, err := NewClusterClient(context.TODO(), client, clusterWithValidKubeConfig)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("only inline credentials are supported"))
		})
		DescribeTable("should error when the kubeconfig uses a credential file or plugin",
			func(userFields, clusterFields string) {
				kubeconfig := strings.Replace(validKubeConfig, "server: https://test-cluster-api:6443\n",
					"server: https://test-cluster-api:6443\n"+clusterFields, 1)
				if userFields != "" {
					kubeconfig += "  user:\n" + userFields
				}
				validSecret.Data[secret.KubeconfigDataName] = []byte(kubeconfig)
				client := fake.NewClientBuilder().WithRuntimeObjects(validSecret).Build()
				_, err := NewClusterClient(context.TODO(), client, clusterWithValidKubeConfig)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("only inline"))
			},
			Entry("client certificate file", "    client-certificate: /tmp/cert\n", ""),
			Entry("client key file", "    client-key: /tmp/key\n", ""),
			Entry("exec plugin", "    exec:\n      apiVersion: client.authentication.k8s.io/v1\n      command: /bin/true\n", ""),
			Entry("auth provider", "    auth-provider:\n      name: oidc\n", ""),
			Entry("certificate authority file", "", "    certificate-authority: /tmp/ca\n"),
		)
		It("should create a non-nil client when the kubeconfig has inline credentials", func() {
			validSecret.Data[secret.KubeconfigDataName] = []byte(validKubeConfig + "  user:\n    token: inline-token\n")
			client := fake.NewClientBuilder().WithRuntimeObjects(validSecret).Build()
			c, err := NewClusterClient(context.TODO(), client, clusterWithValidKubeConfig)
			Expect(err).ToNot(HaveOccurred())
			Expect(c).To(Not(BeNil()))
		})
		It("should error when the storage client kubeconfig names a token file", func() {
			validSecret.Data[secret.KubeconfigDataName] = []byte(validKubeConfig + "  user:\n    tokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token\n")
			client := fake.NewClientBuilder().WithRuntimeObjects(validSecret).Build()
			_, err := NewClusterStorageClient(context.TODO(), client, clusterWithValidKubeConfig)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("only inline credentials are supported"))
		})
		It("should create a non-nil storage client when the kubeconfig has inline credentials", func() {
			validSecret.Data[secret.KubeconfigDataName] = []byte(validKubeConfig + "  user:\n    token: inline-token\n")
			client := fake.NewClientBuilder().WithRuntimeObjects(validSecret).Build()
			c, err := NewClusterStorageClient(context.TODO(), client, clusterWithValidKubeConfig)
			Expect(err).ToNot(HaveOccurred())
			Expect(c).To(Not(BeNil()))
		})
		It("should error with not found message with no cluster kubeconfig", func() {
			client := fake.NewClientBuilder().Build()
			_, err := NewClusterClient(context.TODO(), client, clusterWithNoKubeConfig)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("not found"))
		})
		It("should error with some other error with invalid kubeconfig", func() {
			client := fake.NewClientBuilder().WithRuntimeObjects(invalidSecret).Build()
			_, err := NewClusterClient(context.TODO(), client, clusterWithInvalidKubeConfig)
			Expect(err).To(HaveOccurred())
			Expect(apierrors.IsNotFound(err)).To(BeFalse())
		})
	})

	Describe("validateKubeconfig", func() {
		const header = `
apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://test-cluster-api:6443
contexts:
- name: ctx
  context:
    cluster: c
    user: clean
current-context: ctx
users:
`

		It("should reject a bad user that is not used by the current context", func() {
			kubeconfig := header + "- name: clean\n  user:\n    token: inline-token\n" +
				"- name: unused\n  user:\n    tokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token\n"
			err := validateKubeconfig([]byte(kubeconfig))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("only inline"))
		})
		It("should accept inline certificate data", func() {
			kubeconfig := strings.Replace(header, "server: https://test-cluster-api:6443\n",
				"server: https://test-cluster-api:6443\n    certificate-authority-data: Y2E=\n", 1) +
				"- name: clean\n  user:\n    client-certificate-data: Y2VydA==\n    client-key-data: a2V5\n"
			Expect(validateKubeconfig([]byte(kubeconfig))).To(Succeed())
		})
	})
})
