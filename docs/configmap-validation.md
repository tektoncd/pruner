<!--
---
linkTitle: 'ConfigMap Validation'
weight: 51
---
-->

# ConfigMap Validation

Tekton Pruner uses a ValidatingWebhook to ensure ConfigMaps meet required specifications before they are created or updated in the cluster. This document explains how the validation works and what requirements must be met.

## Overview

The pruner webhook validates ConfigMaps to:
- Enforce required labels and naming conventions
- Prevent invalid configurations from being applied
- Protect against accidental deletion of critical configs
- Ensure namespace-level configs respect global boundaries

## How Validation Works

The validation webhook is automatically installed with pruner and intercepts ConfigMap CREATE, UPDATE, and DELETE operations. It only validates ConfigMaps with the label `app.kubernetes.io/part-of: tekton-pruner`, ensuring regular ConfigMaps in your cluster are unaffected.

## Validation Rules

### 1. Required Labels

**All pruner ConfigMaps MUST have these labels:**

```yaml
metadata:
  labels:
    app.kubernetes.io/part-of: tekton-pruner
    pruner.tekton.dev/config-type: <global|namespace>
```

**Validation checks:**
- Both labels must be present
- `app.kubernetes.io/part-of` must equal `tekton-pruner`
- `pruner.tekton.dev/config-type` must be either `global` or `namespace`

**Error example:**
```
Invalid pruner ConfigMap labels: ConfigMap must have label app.kubernetes.io/part-of=tekton-pruner
```

**Why the labels matter:** the webhook only receives ConfigMaps that carry these labels. A ConfigMap created *without* them never reaches the webhook, so it is never validated. To make sure unvalidated settings are never applied, the pruner controller **ignores** any pruner ConfigMap that is missing the labels (or has the wrong `config-type` for its kind), even if its name is correct. It logs a warning and does not load it.

**Changing labels on an existing config:** an update that removes or changes the labels of a pruner ConfigMap is rejected with the error above. Otherwise the ConfigMap could drop out of webhook coverage and later edits or deletes would skip validation.

### 2. Selector Restrictions

**CRITICAL:** Selectors (matchLabels/matchAnnotations) are ONLY supported in namespace-level ConfigMaps (`tekton-pruner-namespace-spec`), NOT in global ConfigMaps.

**Valid - Selectors in Namespace ConfigMap:**

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: tekton-pruner-namespace-spec
  namespace: dev
  labels:
    app.kubernetes.io/part-of: tekton-pruner
    pruner.tekton.dev/config-type: namespace
data:
  ns-config: |
    pipelineRuns:
      - selector:                  # OK - This is a namespace ConfigMap
          - matchLabels:
              app: myapp
        ttlSecondsAfterFinished: 1800
```

**Invalid - Selectors in Global ConfigMap:**

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: tekton-pruner-default-spec
  namespace: tekton-pipelines
  labels:
    app.kubernetes.io/part-of: tekton-pruner
    pruner.tekton.dev/config-type: global
data:
  global-config: |
    namespaces:
      dev:
        pipelineRuns:
          - selector:              # WILL FAIL VALIDATION
              - matchLabels:
                  app: myapp
        ttlSecondsAfterFinished: 1800
```

**Error example:**
```
Invalid pruner configuration: global-config.namespaces.dev.pipelineRuns[0]: 
selectors are NOT supported in global ConfigMap. 
Use namespace-level ConfigMap (tekton-pruner-namespace-spec) instead
```

**Why this restriction?**
- Selector-based resource matching requires access to the resource's labels/annotations at runtime
- Global ConfigMaps are designed for cluster-wide defaults, not resource-specific matching
- Namespace ConfigMaps provide the correct scope for dynamic resource selection

**See also:** [Resource Groups Tutorial](tutorials/resource-groups.md) for selector usage examples

### 3. Naming Requirements

**Global Config:**
- **Name:** Must be `tekton-pruner-default-spec` (fixed)
- **Namespace:** Must be `tekton-pipelines` (or system namespace)
- **Label:** `pruner.tekton.dev/config-type: global`

**Namespace Config:**
- **Name:** Must be `tekton-pruner-namespace-spec` (fixed)
- **Namespace:** Must be in a user namespace (NOT in system or tekton namespaces)
- **Label:** `pruner.tekton.dev/config-type: namespace`

**Error examples:**
```
Global config must be named 'tekton-pruner-default-spec', got: my-custom-name
```
```
Namespace config must be named 'tekton-pruner-namespace-spec', got: pruner-config
```

### 4. Namespace Restrictions

**Forbidden namespaces for namespace-level configs:**
- System namespaces: `kube-*`, `openshift-*`
- Tekton namespaces: `tekton-pipelines`, `tekton-*`

Attempting to create a namespace-level config in these locations will be rejected. Some of these namespaces (for example `kube-system`) are excluded from the webhook entirely, so the pruner controller also ignores any namespace-level config it finds in a forbidden namespace.

**Error example:**
```
Invalid pruner ConfigMap configuration: wrong config-type label or namespace combination
```

### 5. Configuration Content Validation

The webhook validates configuration data including:

- **Time values**: ttlSecondsAfterFinished must be non-negative
- **History limits**: historyLimit, successfulHistoryLimit, and failedHistoryLimit must be non-negative and cannot exceed global maximums if enforced
- **Selectors** (namespace ConfigMaps only): Label and annotation selectors must have valid key-value pairs; name selectors must be valid resource names

**Note:** Selectors (pipelineRuns, taskRuns arrays with matchLabels/matchAnnotations) are only processed in namespace-level ConfigMaps. They are ignored in global ConfigMaps.

### 6. Deletion Protection

The webhook prevents deletion of the global config if namespace-level configs still exist. You must delete all namespace configs before deleting the global config. Namespace configs can be deleted without restrictions.

Only namespace configs that carry the required labels are counted, because those are the only ones the controller loads. Global ConfigMaps owned by the Tekton operator (a `TektonInstallerSet`) can always be deleted, since the operator recreates them.

### 7. Global Config Enforcement

When creating or updating namespace-level configs, the webhook fetches the global config and validates that namespace values do not exceed global maximums if defined (e.g., maxTTLSecondsAfterFinished, maxHistoryLimit).

## Common Validation Errors

### Missing Labels Error
```
ConfigMap must have labels
```
**Solution:** Add the required labels to your ConfigMap:
```yaml
labels:
  app.kubernetes.io/part-of: tekton-pruner
  pruner.tekton.dev/config-type: global  # or namespace
```

### Wrong Config Type Error
```
label pruner.tekton.dev/config-type must be 'global' or 'namespace', got: local
```
**Solution:** Use only `global` or `namespace` as config-type values.

### Wrong Name Error
```
Global config must be named 'tekton-pruner-default-spec', got: tekton-pruner-config
```
**Solution:** Use the exact required name:
- Global: `tekton-pruner-default-spec`
- Namespace: `tekton-pruner-namespace-spec`

### Exceeds Global Limit Error
```
Invalid pruner configuration: namespace config ttlSecondsAfterFinished (172800) exceeds global maximum (86400)
```
**Solution:** Reduce the namespace value to be within global limits, or request admin to increase global maximum.

### Deletion Blocked Error
```
Cannot delete global config: 2 namespace config(s) still exist
```
**Solution:** Delete all namespace configs first:
```bash
kubectl delete cm tekton-pruner-namespace-spec -n dev
kubectl delete cm tekton-pruner-namespace-spec -n staging
# Then delete global config
kubectl delete cm tekton-pruner-default-spec -n tekton-pipelines
```

## Troubleshooting

### Verify Webhook Status

```bash
# Check webhook configuration
kubectl get validatingwebhookconfigurations tekton-pruner-validating-webhook

# Check webhook pod and service
kubectl get pods,svc -n tekton-pipelines -l app.kubernetes.io/component=webhook

# View webhook logs
kubectl logs -n tekton-pipelines -l app.kubernetes.io/component=webhook
```

### Test Validation

Create a labeled but invalid namespace ConfigMap to verify the webhook is functioning (the labels are needed, otherwise the request never reaches the webhook):

```bash
kubectl create namespace pruner-webhook-test
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: ConfigMap
metadata:
  name: tekton-pruner-namespace-spec
  namespace: pruner-webhook-test
  labels:
    app.kubernetes.io/part-of: tekton-pruner
    pruner.tekton.dev/config-type: namespace
data:
  ns-config: |
    ttlSecondsAfterFinished: -1
EOF
kubectl delete namespace pruner-webhook-test
```

Expected error: `admission webhook ... denied the request: Invalid pruner configuration: ...`

### Pruning Stopped or a Namespace Config Is Ignored

The controller ignores pruner ConfigMaps that do not carry the required labels (see [Required Labels](#1-required-labels)). If the global config is ignored, no pruning settings are loaded. Look for warnings such as `Rejecting global ConfigMap with invalid labels` or `Ignoring namespace pruner ConfigMap that is not eligible to be loaded` in the controller logs.

List pruner ConfigMaps together with their labels:

```bash
kubectl get cm -A --field-selector metadata.name=tekton-pruner-default-spec \
  -L app.kubernetes.io/part-of,pruner.tekton.dev/config-type
kubectl get cm -A --field-selector metadata.name=tekton-pruner-namespace-spec \
  -L app.kubernetes.io/part-of,pruner.tekton.dev/config-type
```

Add any missing labels (adding them is validated by the webhook like any other update):

```bash
kubectl label cm tekton-pruner-default-spec -n tekton-pipelines \
  app.kubernetes.io/part-of=tekton-pruner pruner.tekton.dev/config-type=global
kubectl label cm tekton-pruner-namespace-spec -n <namespace> \
  app.kubernetes.io/part-of=tekton-pruner pruner.tekton.dev/config-type=namespace
```

## Bypassing Validation

Validation cannot be bypassed by editing labels. Removing or changing the labels of a pruner ConfigMap is rejected by the webhook. A ConfigMap created without the labels skips the webhook, but the controller ignores it, so its settings never take effect. To change a configuration, fix the values so they pass validation.

## Best Practices

1. **Always include required labels** from the start
2. **Use exact naming conventions** for global and namespace configs
3. **Test configurations** in a non-production namespace first
4. **Check validation errors** carefully - they indicate what needs to be fixed
5. **Monitor webhook logs** when rolling out new configurations
6. **Delete namespace configs** before attempting to delete global config

## Related Documentation

- [Getting Started](tutorials/getting-started.md) - Basic configuration setup
- [Namespace Configuration](tutorials/namespace-configuration.md) - Namespace-level config details
- [Troubleshooting](troubleshooting.md) - General troubleshooting guide
