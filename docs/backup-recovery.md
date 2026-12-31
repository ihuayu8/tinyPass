# Control-plane recovery and database backup safety

**Full** backup contains a consistent SQLite snapshot or PostgreSQL logical dump,
the active master secret key, available Compose stacks, and optional certificates.
A missing pg_dump, failed dump, unreadable included file, absent key, or incomplete
manifest is a failure, not a successful full backup. The runtime image includes
PostgreSQL clients; verify client/server major-version compatibility before scheduling
backups. Use **Files only** direct export for filesystem assets only; it cannot
recover the control-plane database or secret key.

Archive inspection does not apply changes. The Settings UI validates and shows the
manifest before confirmation; the CLI can also inspect:
    
    tinypass inspect-platform /path/to/trusted-backup.tar.gz

Only use trusted tinyPass-generated archives. PostgreSQL dumps contain executable SQL.
Never restore an unknown archive in a privileged environment.

For a new, isolated control plane:

1. Stop or isolate the original and keep its data directory and backups intact.
2. Choose a **new, non-existing** target data directory. SQLite recovery needs no
   external DB. For PostgreSQL, create a dedicated empty database with the appropriate
   owner/permissions, and set TINYPASS_RESTORE_DB_DSN to that database's connection URL
   securely (do not echo credentials in logs). The command refuses an existing data
   directory, occupied database, or the configured live DSN.
3. Run a one-shot process using the same tinyPass image/binary:

       tinypass restore-platform /path/to/trusted-backup.tar.gz /path/to/new-data

   It verifies archive membership, restores into an isolated target, and checks the
   required database tables. If import or cutover fails, do not use a partially
   prepared target; investigate and retry with a new empty target.
4. Start an isolated server pointing to the new data directory and, for PostgreSQL,
   the same new database via TINYPASS_DB_DSN. Use the recovered key, not a different
   environment override. Verify login, project counts, decryptability of a known
   encrypted value, and route configuration. Only switch traffic after checks pass.
   Keep the previous server available for rollback.

For a live SQLite control plane, the UI also offers the existing restart-staging
path, requiring successful pre-restore snapshot. If an external master-key override
is configured, use the offline route instead. PostgreSQL in-place control-plane
restore is deliberately refused. A backup's successful creation is not proof of
successful recovery: rehearse against disposable targets.

## Business databases

| Engine | Archive | New empty instance | Explicit in-place |
|---|---|---|---|
| PostgreSQL | Logical SQL | Supported, single running task, preflight emptiness, transactional SQL and post-query | Supported; stop client writes |
| MySQL/MariaDB | Logical SQL | Supported, single running task, preflight emptiness and post-query | Supported; stop client writes |
| MongoDB | Configured application database only (mongodump archive) | Supported, scoped source-to-target namespace mapping, empty collection check, no drop, post-restore collection check | Configured application namespace only; destructive drop, stop writers |
| Redis | RDB | Not yet supported | Not supported; download and follow offline Redis RDB procedure |

Deploy a new isolated instance with its own volume and credentials, select it as the
restore target in the source service's backup panel, and verify counts and representative
records before manually changing client credentials. No automatic application cutover
occurs. Remote empty-instance restore requires a matching updated agent. A server-side
post-import query only confirms reachability, not semantic equality of every row.


MongoDB recovery accepts conservative application database names (letters, digits, underscore, hyphen; not admin/local/config). Historical all-database archives restore only the source service's configured application namespace; unrelated namespaces and user/role records are not imported. If no collection matches, new-target restore reports failure rather than success. For full-instance MongoDB disaster recovery, retain older archives and use an explicit offline MongoDB procedure. Remote nodes require updated agents for scoped MongoDB backup, in-place restore, and empty-target operations.
