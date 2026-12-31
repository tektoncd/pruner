/*
Copyright 2025 The Tekton Authors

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

package namespaceprunerconfig

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tektoncd/pruner/pkg/config"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"
	"knative.dev/pkg/logging"
	logtesting "knative.dev/pkg/logging/testing"
)

// TestIsNamespacePrunerConfigMap verifies the informer filter.
func TestIsNamespacePrunerConfigMap(t *testing.T) {
	labeled := func() *corev1.ConfigMap { return newTestConfigMap("team-a", "") }

	tests := []struct {
		name string
		obj  interface{}
		want bool
	}{
		{
			name: "labeled namespace config",
			obj:  labeled(),
			want: true,
		},
		{
			name: "tombstone wrapping a labeled namespace config",
			obj:  cache.DeletedFinalStateUnknown{Key: "team-a/" + config.PrunerNamespaceConfigMapName, Obj: labeled()},
			want: true,
		},
		{
			name: "wrong name",
			obj: func() *corev1.ConfigMap {
				cm := labeled()
				cm.Name = "some-other-config"
				return cm
			}(),
			want: false,
		},
		{
			name: "no labels",
			obj: func() *corev1.ConfigMap {
				cm := labeled()
				cm.Labels = nil
				return cm
			}(),
			want: false,
		},
		{
			name: "missing part-of label",
			obj: func() *corev1.ConfigMap {
				cm := labeled()
				delete(cm.Labels, config.LabelPartOf)
				return cm
			}(),
			want: false,
		},
		{
			name: "wrong part-of value",
			obj: func() *corev1.ConfigMap {
				cm := labeled()
				cm.Labels[config.LabelPartOf] = "something-else"
				return cm
			}(),
			want: false,
		},
		{
			name: "missing config-type label",
			obj: func() *corev1.ConfigMap {
				cm := labeled()
				delete(cm.Labels, config.LabelConfigType)
				return cm
			}(),
			want: false,
		},
		{
			name: "global config-type",
			obj: func() *corev1.ConfigMap {
				cm := labeled()
				cm.Labels[config.LabelConfigType] = config.LabelConfigTypeGlobal
				return cm
			}(),
			want: false,
		},
		{
			name: "labeled config in kube-system (not covered by the webhook)",
			obj:  newTestConfigMap("kube-system", ""),
			want: false,
		},
		{
			name: "tombstone wrapping an unlabeled config",
			obj: cache.DeletedFinalStateUnknown{Obj: func() *corev1.ConfigMap {
				cm := labeled()
				cm.Labels = nil
				return cm
			}()},
			want: false,
		},
		{
			name: "not a ConfigMap",
			obj:  &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: config.PrunerNamespaceConfigMapName, Namespace: "team-a"}},
			want: false,
		},
	}

	logger := logtesting.TestLogger(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isNamespacePrunerConfigMap(logger, tt.obj))
		})
	}
}

// enableNamespaceLevelConfig sets enforcedConfigLevel=namespace and resets it after the test.
func enableNamespaceLevelConfig(ctx context.Context, t *testing.T) {
	t.Helper()
	globalCM := func(data string) *corev1.ConfigMap {
		return &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      config.PrunerConfigMapName,
				Namespace: "tekton-pipelines",
				Labels: map[string]string{
					config.LabelPartOf:     config.LabelPartOfValue,
					config.LabelConfigType: config.LabelConfigTypeGlobal,
				},
			},
			Data: map[string]string{config.PrunerGlobalConfigKey: data},
		}
	}
	if err := config.PrunerConfigStore.LoadGlobalConfig(ctx, globalCM("enforcedConfigLevel: namespace")); err != nil {
		t.Fatalf("failed to load global config: %v", err)
	}
	t.Cleanup(func() { _ = config.PrunerConfigStore.LoadGlobalConfig(ctx, globalCM("")) })
}

// TestReconcileEvictsConfigWhenLabelsRemoved verifies stale config is evicted without requeue.
func TestReconcileEvictsConfigWhenLabelsRemoved(t *testing.T) {
	ctx := logging.WithLogger(context.Background(), logtesting.TestLogger(t))
	enableNamespaceLevelConfig(ctx, t)
	const ns = "evict-on-label-removal-ns"
	key := ns + "/" + config.PrunerNamespaceConfigMapName

	cm := newTestConfigMap(ns, "ttlSecondsAfterFinished: 61")
	kubeClient := fake.NewSimpleClientset(cm)
	reconciler := &Reconciler{kubeclient: kubeClient}
	t.Cleanup(func() { config.PrunerConfigStore.DeleteNamespaceConfig(ctx, ns) })

	// Load the labeled config
	assert.NoError(t, reconciler.Reconcile(ctx, key))
	ttl, _ := config.PrunerConfigStore.GetPipelineTTLSecondsAfterFinished(ns, "", config.SelectorSpec{})
	if assert.NotNil(t, ttl) {
		assert.Equal(t, int32(61), *ttl)
	}

	// Strip the part-of label and change the data
	updated := cm.DeepCopy()
	delete(updated.Labels, config.LabelPartOf)
	updated.Data[config.PrunerNamespaceConfigKey] = "ttlSecondsAfterFinished: 5"
	_, err := kubeClient.CoreV1().ConfigMaps(ns).Update(ctx, updated, metav1.UpdateOptions{})
	assert.NoError(t, err)

	// Must succeed and evict the cached config
	assert.NoError(t, reconciler.Reconcile(ctx, key))
	ttl, _ = config.PrunerConfigStore.GetPipelineTTLSecondsAfterFinished(ns, "", config.SelectorSpec{})
	if ttl != nil {
		assert.NotEqual(t, int32(61), *ttl, "stale namespace config should have been evicted")
		assert.NotEqual(t, int32(5), *ttl, "unvalidated data from the unlabeled ConfigMap must not be loaded")
	}
}

// TestReconcileIgnoresUnlabeledConfigMap verifies an unlabeled ConfigMap is never loaded.
func TestReconcileIgnoresUnlabeledConfigMap(t *testing.T) {
	ctx := logging.WithLogger(context.Background(), logtesting.TestLogger(t))
	enableNamespaceLevelConfig(ctx, t)
	const ns = "unlabeled-config-ns"

	cm := newTestConfigMap(ns, "ttlSecondsAfterFinished: 7")
	cm.Labels = nil
	reconciler := &Reconciler{kubeclient: fake.NewSimpleClientset(cm)}
	t.Cleanup(func() { config.PrunerConfigStore.DeleteNamespaceConfig(ctx, ns) })

	assert.NoError(t, reconciler.Reconcile(ctx, ns+"/"+config.PrunerNamespaceConfigMapName))
	ttl, _ := config.PrunerConfigStore.GetPipelineTTLSecondsAfterFinished(ns, "", config.SelectorSpec{})
	if ttl != nil {
		assert.NotEqual(t, int32(7), *ttl, "unlabeled ConfigMap must not be loaded")
	}
}
