# villagesql-operator

A Kubernetes operator that provisions and manages a single-instance
[VillageSQL](https://villagesql.com) database from a `VillageDB` custom resource.

This project is an MVP built with Kubebuilder and controller-runtime to demonstrate
Kubernetes operator development: CRDs, reconciliation, owned resources, persistent
storage, credentials, and status conditions.

## Status

Work in progress. The project is built in phases; see `docs/environment-assessment.md`
for the verified behavior of the `villagesql/server:mysql-9.7_0.0.8` image the operator
is designed around.

## Prerequisites

- Go 1.26+
- Docker
- kubectl
- kind
- Kubebuilder v4 (only needed to scaffold new APIs)

## Build

```sh
make build
```
