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
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	corev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	storagev1 "k8s.io/client-go/kubernetes/typed/storage/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	kcfg "sigs.k8s.io/cluster-api/util/kubeconfig"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// acquireRestConfig retrieves the REST configuration for a given cluster.
func acquireRestConfig(ctx context.Context, c client.Client, cluster *clusterv1.Cluster) (*rest.Config, error) {
	kubeconfig, err := kcfg.FromSecret(ctx, c, types.NamespacedName{
		Name:      cluster.Name,
		Namespace: cluster.Namespace,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve kubeconfig secret for Cluster %q in namespace %q: %w",
			cluster.Name, cluster.Namespace, err)
	}

	if err = validateKubeconfig(kubeconfig); err != nil {
		return nil, fmt.Errorf("failed to create client configuration for Cluster %q in namespace %q: %w",
			cluster.Name, cluster.Namespace, err)
	}

	restConfig, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create client configuration for Cluster %q in namespace %q: %w",
			cluster.Name, cluster.Namespace, err)
	}

	return restConfig, nil
}

// validateKubeconfig rejects a kubeconfig whose credentials are not carried
// inline: file paths and plugins would be resolved in this controller.
func validateKubeconfig(kubeconfig []byte) error {
	config, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return err
	}

	for name, authInfo := range config.AuthInfos {
		if authInfo.TokenFile != "" || authInfo.ClientCertificate != "" || authInfo.ClientKey != "" ||
			authInfo.Exec != nil || authInfo.AuthProvider != nil {
			return fmt.Errorf("user %q uses a credential file or plugin, only inline credentials are supported", name)
		}
	}

	for name, clusterInfo := range config.Clusters {
		if clusterInfo.CertificateAuthority != "" {
			return fmt.Errorf("cluster %q uses a certificate authority file, only inline data is supported", name)
		}
	}

	return nil
}

// NewClusterClient creates a new ClusterClient.
func NewClusterClient(ctx context.Context, c client.Client, cluster *clusterv1.Cluster) (corev1.CoreV1Interface, error) {
	restConfig, err := acquireRestConfig(ctx, c, cluster)
	if err != nil {
		return nil, err
	}

	return corev1.NewForConfig(restConfig)
}

// NewClusterStorageClient creates a storage client for the workload cluster.
func NewClusterStorageClient(ctx context.Context, c client.Client, cluster *clusterv1.Cluster) (storagev1.StorageV1Interface, error) {
	restConfig, err := acquireRestConfig(ctx, c, cluster)
	if err != nil {
		return nil, err
	}

	return storagev1.NewForConfig(restConfig)
}
