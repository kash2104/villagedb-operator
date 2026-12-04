# Environment assessment

Recorded on 2026-12-04 before any operator code was written.

## Tooling

| Tool | Version |
|---|---|
| Go | 1.27.2 linux/amd64 |
| Docker | 29.10.0 (amd64) |
| kubectl | v1.34.1 (Kustomize v5.7.1) |
| kind | v0.27.0 |
| Kubebuilder | v4.15.0 |

Scaffolded dependencies: controller-runtime v0.24.1, k8s.io/* v0.36.0.

## VillageSQL image: `villagesql/server:mysql-9.7_0.0.8`

| Check | Verified result |
|---|---|
| Pull | Succeeds, index digest `sha256:237918bb9f0e8ebe4347fe5cd6e2a02176aab91df96ca1b408fe6540974cddc5` |
| Architectures | `linux/amd64`, `linux/arm64` |
| Base | Ubuntu 24.04, entrypoint `docker-entrypoint.sh`, command `mysqld` |
| Server version | `9.7.2-villagesql-0.0.8` |
| Runtime user | Entrypoint starts as root, fixes ownership, then drops to `mysql` (uid/gid 999) |
| Data directory | `/var/lib/mysql/` (declared image volume) |
| Ports | 3306 (MySQL protocol), 33060 (X protocol) |
| First initialization | About 18 seconds on this machine |
| Client tools | `/usr/bin/mysql` and `/usr/bin/mysqladmin` are present |

### Initialization environment

The entrypoint refuses to initialize an empty data directory unless one of these is set:

- `MYSQL_ROOT_PASSWORD`
- `MYSQL_ALLOW_EMPTY_PASSWORD`
- `MYSQL_RANDOM_ROOT_PASSWORD`
- `MYSQL_ROOT_PASSWORD_CACHING_SHA2_HASH_HEX`

`MYSQL_ROOT_HOST` defaults to `%`, so `root` can connect over TCP from any host.
The operator uses `MYSQL_ROOT_PASSWORD` only.

### Readiness and liveness

- During first initialization the entrypoint runs a temporary server with
  `--skip-networking`. A TCP connection to `127.0.0.1:3306` therefore only succeeds
  once the real server is running.
- `mysqladmin ping` exits `0` even when authentication fails (it prints
  `Access denied` but still reports the server alive). It is only suitable as a
  liveness check.
- `mysql -h127.0.0.1 -uroot -e 'SELECT 1'` exits `1` on authentication failure and
  `0` on success. Supplying the password through `MYSQL_PWD` keeps it off the
  process command line. This is the readiness check.

### Persistence

1. Started a container with a named volume at `/var/lib/mysql` and wrote a row.
2. Removed the container and started a new one on the same volume with a
   *different* `MYSQL_ROOT_PASSWORD`.
3. The row was still present, initialization was skipped, the original password
   still worked, and the new password was rejected.

Consequence for the operator: the root password lives inside the data directory
after first initialization. Regenerating the credentials Secret would make it
disagree with the database, so a missing Secret for an existing database must be
reported, not silently replaced.
