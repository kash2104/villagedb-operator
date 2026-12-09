# villagesql-operator

A Kubernetes operator that provisions and manages a single-instance
[VillageSQL](https://villagesql.com) database from a `VillageDB` custom resource.

## Overview

You declare a database:

```yaml
apiVersion: database.villagesql.com/v1alpha1
kind: VillageDB
metadata:
  name: demo-db
spec:
  version: mysql-9.7_0.0.8
  storage:
    size: 5Gi
```

The operator creates a credentials Secret, a PersistentVolumeClaim, a StatefulSet running
`villagesql/server:<spec.version>`, and a ClusterIP Service. It reports when the database is
actually accepting authenticated connections, repairs deleted or modified resources, and lets
Kubernetes garbage collection remove everything, including the data volume, when the
`VillageDB` is deleted.

This is an MVP built to demonstrate operator development with Kubebuilder and
controller-runtime. It is not a production database platform; see
[Current limitations](#current-limitations).

## Problem statement

Running a stateful database on Kubernetes by hand means writing and keeping in sync a Secret,
a PVC, a StatefulSet with correct probes and volume mounts, and a Service, then noticing and
repairing drift when any of them changes. A `Running` pod also does not mean the database is
usable. The operator turns that into one declarative object with a status that reflects real
database readiness.

## Architecture

```text
kubectl apply ──► API server ──► VillageDB (CRD, validated by OpenAPI + CEL)
                                   │ watch
                                   ▼
                    villagesql-operator (controller-runtime manager)
                    VillageDBReconciler.Reconcile
                      1. get VillageDB (NotFound → done)
                      2. ensure Secret      <name>-credentials
                      3. ensure PVC         <name>-data
                      4. ensure StatefulSet <name>     (1 replica)
                      5. ensure Service     <name>     (ClusterIP :3306)
                      6. read pod <name>-0 → compute conditions → write status if changed
                                   │ owner references (controller=true)
                                   ▼
        Secret   PVC ◄── mounted at /var/lib/mysql ── Pod <name>-0 ◄── StatefulSet
                                                         ▲
                                       Service ──────────┘ selects app.kubernetes.io/{name,instance}
```

Watches that trigger reconciliation:

| Source | How it maps to a VillageDB |
|---|---|
| `VillageDB` | Itself, only when `metadata.generation` changes (status writes do not re-trigger) |
| PVC, StatefulSet, Service | Controller owner reference |
| Secret | Name `<name>-credentials`, so a hand-restored Secret without an owner is noticed |
| Pod | `app.kubernetes.io/instance` label; the Pod cache only holds Pods labelled `app.kubernetes.io/managed-by=villagesql-operator` |

Code layout:

| Path | Responsibility |
|---|---|
| `api/v1alpha1/villagedb_types.go` | `VillageDB` spec/status, phases, condition types and reasons, validation markers |
| `internal/controller/villagedb_controller.go` | Reconcile orchestration, create/adopt/update logic, watches, RBAC markers |
| `internal/controller/resources.go` | Pure builders for the Secret, PVC, StatefulSet and Service, plus field-level drift mutators |
| `internal/controller/status.go` | Derives phase and conditions from observed resources and writes status only when it changed |
| `cmd/main.go` | Manager setup |
| `test/e2e` | Lifecycle tests against a real kind cluster |

## Technologies used

| Component | Version used during development |
|---|---|
| Go | 1.27.2 toolchain, module targets Go 1.26 |
| Kubebuilder | v4.15.0 |
| controller-runtime | v0.24.1 |
| Kubernetes libraries | v0.36.0 |
| controller-gen | v0.21.0 |
| kind | v0.27.0 (node image Kubernetes v1.32.2) |
| Database image | `villagesql/server:mysql-9.7_0.0.8` (amd64 and arm64) |

The image listens on port 3306, keeps its data in `/var/lib/mysql`, and needs
`MYSQL_ROOT_PASSWORD` the first time it initializes an empty data directory. After that the
password lives in the data directory and a changed `MYSQL_ROOT_PASSWORD` is ignored.

## Prerequisites

- Go 1.26 or newer
- Docker
- kubectl
- kind
- Network access to Docker Hub for `villagesql/server`, `golang` and `gcr.io/distroless/static`

`controller-gen`, `kustomize` and the envtest binaries are downloaded into `./bin` by the
Makefile on first use.

## Getting the code

```sh
git clone https://github.com/kash2104/villagedb-operator.git
cd villagedb-operator
```

All commands below are run from the repository root.

## Local development

```sh
make build        # regenerate code and manifests, vet, compile bin/manager
make test         # unit tests and envtest integration tests
```

To run the controller from your workstation against the current kubeconfig context instead of
deploying it:

```sh
make install      # install the CRD
make run          # runs ./cmd/main.go in the foreground
```

## kind cluster setup

```sh
kind create cluster --name villagedb
```

The VillageSQL image is about 1.2 GB. Loading it into kind avoids pulling it inside the node:

```sh
docker pull villagesql/server:mysql-9.7_0.0.8
kind load docker-image villagesql/server:mysql-9.7_0.0.8 --name villagedb
```

## CRD installation

```sh
make install
kubectl get crd villagedbs.database.villagesql.com
```

## Operator installation

```sh
make docker-build
kind load docker-image villagesql-operator:0.1.0 --name villagedb
make deploy
kubectl -n villagesql-operator-system rollout status deployment/villagesql-operator-controller-manager
```

`make deploy` also installs the CRD, so `make install` is only needed when you run the
controller with `make run`. The image tag defaults to `villagesql-operator:0.1.0`; override it
with `IMG=...` on `docker-build`, `kind load` and `deploy`.

## Sample VillageDB

```sh
kubectl apply -f config/samples/database_v1alpha1_villagedb.yaml
kubectl wait --for=condition=Ready villagedb/demo-db --timeout=5m
kubectl get villagedb demo-db -o wide
```

```text
NAME      VERSION           PHASE     READY   ENDPOINT                                 AGE
demo-db   mysql-9.7_0.0.8   Running   True    demo-db.default.svc.cluster.local:3306   40s
```

Validation rejects a missing `version` or `storage.size`, the `latest` tag, tags that are not
valid image tags, storage below `1Gi`, and any change to `version` or `storage.size` after
creation.

## Connecting to the database

The root password is in the `<name>-credentials` Secret:

```sh
kubectl get secret demo-db-credentials -o jsonpath='{.data.MYSQL_ROOT_PASSWORD}' | base64 -d; echo
```

From inside the cluster, connect to `<name>.<namespace>.svc.cluster.local:3306` as `root`.
For example, using the client bundled in the database image:

```sh
kubectl exec demo-db-0 -- sh -c \
  'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -h demo-db.default.svc.cluster.local -uroot -e "SELECT VERSION()"'
```

From your workstation, port-forward the Service and use any MySQL-compatible client. The
example below uses the client from the VillageSQL image so nothing else needs to be installed:

```sh
kubectl port-forward svc/demo-db 13306:3306 &
docker run --rm --network host \
  -e MYSQL_PWD="$(kubectl get secret demo-db-credentials -o jsonpath='{.data.MYSQL_ROOT_PASSWORD}' | base64 -d)" \
  villagesql/server:mysql-9.7_0.0.8 mysql -h127.0.0.1 -P13306 -uroot -e "SELECT VERSION()"
```

## How reconciliation works

Every reconcile is level-triggered: it compares the cluster with the `VillageDB` and fixes the
difference, regardless of which event woke it up.

1. **Fetch** the `VillageDB`. If it is gone or being deleted, there is nothing to do; garbage
   collection removes the children.
2. **Secret.** If `<name>-credentials` exists it is reused unchanged. If it does not exist and
   the PVC does not exist either, a 32-character password is generated with `crypto/rand` and
   stored under `MYSQL_ROOT_PASSWORD`. If the Secret is missing but the PVC exists, the
   operator does **not** generate a new password, because VillageSQL keeps the password inside
   the data directory and ignores `MYSQL_ROOT_PASSWORD` once initialized. Status reports
   `MissingCredentials` until the original Secret is restored.
3. **PVC.** Created with the requested size if missing. A PVC that is being deleted is reported
   as `StorageMissing`. Once it is fully gone it is recreated empty and a `StorageRecreated`
   warning event is emitted, because the previous data cannot be recovered by the operator.
   Size changes are rejected by the CRD; a PVC whose request differs from the spec is reported
   as `StorageMismatch` and left untouched.
4. **StatefulSet.** Created if missing. Otherwise only the fields the operator owns are
   compared and restored: replicas, labels, image, ports, environment, volume mounts, volumes,
   probes and termination grace period. Fields defaulted by the API server are left alone, so
   an unchanged object is never rewritten. A diverged immutable selector or `serviceName` is
   reported as `ResourceConflict` instead of being force-replaced.
5. **Service.** Created if missing, and its type, selector and ports are restored if changed.
6. **Status.** Conditions are computed from the PVC, StatefulSet and Pod and written only if
   they differ from the current status.

Ownership rules applied to every child resource:

- Controlled by this `VillageDB`: managed.
- Same name but no controller owner, for example a hand-restored Secret: adopted by adding the
  owner reference and standard labels.
- Controlled by something else: never modified; reported as `ResourceConflict`.

Errors: API errors are returned to controller-runtime and retried with exponential backoff.
Optimistic-concurrency conflicts are requeued after one second without logging an error.

## Resource naming and ownership

For a `VillageDB` named `demo-db`:

| Resource | Name | Notes |
|---|---|---|
| Secret | `demo-db-credentials` | key `MYSQL_ROOT_PASSWORD` |
| PersistentVolumeClaim | `demo-db-data` | `ReadWriteOnce`, default StorageClass |
| StatefulSet | `demo-db` | 1 replica, pod `demo-db-0` |
| Service | `demo-db` | ClusterIP, port 3306 named `mysql` |

All four carry an owner reference to the `VillageDB` with `controller: true` and
`blockOwnerDeletion: true`, and these labels:

```text
app.kubernetes.io/name=villagesql
app.kubernetes.io/instance=<name>
app.kubernetes.io/component=database
app.kubernetes.io/managed-by=villagesql-operator
```

The PVC is a standalone object referenced by the pod template, not a StatefulSet
`volumeClaimTemplate`, so it has the required name and is owned directly by the `VillageDB`.

## Status conditions

```sh
kubectl get villagedb demo-db -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}'
```

| Field | Meaning |
|---|---|
| `status.phase` | `Pending`, `Running` or `Failed` |
| `status.endpoint` | `<name>.<namespace>.svc.cluster.local:3306` |
| `status.observedVersion` | Image tag of the pod that last became available |
| `Available` condition | The database pod passes its readiness probe: an authenticated `SELECT 1` over TCP |
| `Ready` condition | `Available` and no reconciliation problem blocks the desired state |

The two conditions differ when, for example, the credentials Secret has been deleted while the
database keeps serving: `Available=True`, `Ready=False/MissingCredentials`.

| Reason | Phase | Situation |
|---|---|---|
| `Provisioning` | Pending | Resources or the pod are being created |
| `StorageProvisioning` | Pending | The PVC is not bound yet |
| `PodScheduling` | Pending | The pod is not scheduled; the scheduler message is included when unschedulable |
| `DatabaseStarting` | Pending | Container creating or the server initializing (startup probe not yet passed) |
| `DatabaseUnavailable` | Pending | The server is up but readiness fails, the container is waiting, or the pod is terminating |
| `StorageMissing` | Pending | The PVC is being deleted |
| `ResourceCreationFailed` | Pending, or Failed for `Invalid`/`Forbidden`/`BadRequest` API errors | A Kubernetes API call failed |
| `DatabaseReady` | Running | The database accepts authenticated connections |
| `MissingCredentials` | Failed | Secret deleted after the data volume was initialized |
| `InvalidCredentials` | Failed | Secret exists without a `MYSQL_ROOT_PASSWORD` value |
| `ImagePullFailed` | Failed | `spec.version` does not resolve to a pullable image |
| `DatabaseCrashLooping` | Failed | The container keeps exiting |
| `ResourceConflict` | Failed | A child name is taken by another controller, or an immutable field diverged |
| `StorageMismatch` | Failed | The PVC request differs from `spec.storage.size` |

`Failed` means user action is needed; every state is re-evaluated on each reconcile, so the
phase returns to `Running` once the cause is fixed.

Probes on the database container, based on how the image behaves:

| Probe | Command | Why |
|---|---|---|
| startup | `mysqladmin --protocol=TCP -h127.0.0.1 ping`, up to 5 minutes | First initialization runs a temporary server with networking disabled; TCP answers only once the real server is up |
| liveness | same command | `mysqladmin ping` exits 0 even on access denied, so it detects a dead server without restarting on credential problems |
| readiness | `mysql --protocol=TCP -h127.0.0.1 -uroot -e "SELECT 1"` with `MYSQL_PWD` | Proves the server accepts authenticated queries |

## Storage deletion behavior

The storage policy is **delete**. The PVC is owned by the `VillageDB`, so deleting the
`VillageDB` deletes the PVC through owner-reference garbage collection. No finalizer is needed.
The `kubernetes.io/pvc-protection` finalizer keeps the PVC until the database pod has stopped.

Deleting a PVC does not by itself guarantee that the data is erased. What happens to the
volume is decided by the bound PersistentVolume's reclaim policy and the storage provisioner:

| Reclaim policy | Result after the PVC is deleted |
|---|---|
| `Delete` | The provisioner deletes the PV and, if it supports it, the backing storage. With kind's `rancher.io/local-path` default StorageClass the PV and its directory on the node were removed. |
| `Retain` | The PV stays in `Released` state with the data intact. With local-path, deleting the PV object afterwards still left the directory on the node; an administrator has to remove it. |

Check what applies to a database before deleting it:

```sh
kubectl get pv "$(kubectl get pvc demo-db-data -o jsonpath='{.spec.volumeName}')" \
  -o custom-columns=NAME:.metadata.name,RECLAIM:.spec.persistentVolumeReclaimPolicy,CLASS:.spec.storageClassName
```

## Testing

```sh
make test       # unit tests and envtest integration tests (no cluster needed)
make test-e2e   # end-to-end tests in a new kind cluster
go vet ./...
```

`make test` covers resource builders, password generation, status transitions and error
classification as plain unit tests, and runs reconciliation against a real API server with
envtest: provisioning, ownership, password reuse, Service recreation, drift correction,
idempotency (no writes when nothing changed), missing and restored credentials, ownership
conflicts, multiple instances, and CRD validation rules.

`make test-e2e` creates the kind cluster `villagesql-operator-test-e2e`, builds and loads the
operator image, loads the VillageSQL image, deploys the operator, and verifies: provisioning and
an SQL round trip through the Service DNS name, pod deletion recovery with data intact, Service
recreation, missing-credentials reporting and recovery, operator restart, isolation between two
instances, and garbage collection of every child resource and the PV. The cluster is deleted
when the suite passes and kept for debugging when it fails.

## Cleanup

```sh
kubectl delete villagedb demo-db
make undeploy
kind delete cluster --name villagedb
```

## Current limitations

- One database pod per `VillageDB`; no replication, high availability or failover.
- No backup, restore or point-in-time recovery.
- No version upgrades: `spec.version` is immutable.
- No storage expansion: `spec.storage.size` is immutable, and the default StorageClass is always used.
- Only the `root` account is provisioned; no application users or databases are created.
- No TLS configuration for client connections.
- No resource requests or limits on the database container.
- Credentials are only reported missing, never recovered automatically.
- A PVC deleted while the `VillageDB` exists is recreated empty; the previous data is lost.
- The manager caches all Secrets cluster-wide, because restored Secrets must be visible even
  without the operator's labels.
- Extension lifecycle, multi-tenancy, external APIs and cloud provisioning are out of scope.

## Future improvements

- Backups to object storage with scheduled snapshots, and restore into a new `VillageDB`.
- Supported in-place upgrades with pre-upgrade checks.
- Volume expansion when the StorageClass allows it.
- Configurable StorageClass, resources, database users and `my.cnf` settings.
- TLS certificates for client connections.
- A validating webhook for checks CEL cannot express, such as verifying that the image tag exists.
- Restrict the Secret cache with a label selector and read unlabelled Secrets through an uncached client.
- Metrics and alerts for readiness transitions.
