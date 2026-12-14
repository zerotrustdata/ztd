Saved from: https://prometheus.io/docs/prometheus/latest/storage/
Retrieved: 2026-12-14
Copyright: (c) Prometheus Authors. License: Documentation distributed under CC BY 4.0.
Excerpt: Storage, from the introduction through "Right-Sizing Retention Size"

# Storage

Prometheus includes a local on-disk time series database, but also optionally integrates with remote storage systems.

## Local storage

Prometheus's local time series database stores data in a custom, highly efficient format on local storage.

### On-disk layout

Ingested samples are grouped into two-hour blocks. Each block consists of a directory that
contains a chunks subdirectory with all the time series samples for that time window,
a metadata file, and an index file (which maps metric names and labels to the time series
in the chunks directory). The samples in the chunks directory are organized into one
or more segment files, each up to 512 MB by default. When series are deleted via the API,
the deletion records are stored in separate tombstone files rather than being immediately
removed from the chunk segments.

The current block for incoming samples is kept in memory and is not fully
persisted. It is secured against crashes by a write-ahead log (WAL) that can be
replayed when the Prometheus server restarts. Write-ahead log files are stored
in the `wal` directory in 128MB segments. These files contain raw data that
has not yet been compacted; thus they are significantly larger than regular block
files. Prometheus will retain a minimum of three write-ahead log files.
High-traffic servers may retain more than three WAL files in order to keep at
least two hours of raw data.

A Prometheus server's data directory looks something like this:

```
./data
├── 01BKGV7JBM69T2G1BGBGM6KB12
│   └── meta.json
├── 01BKGTZQ1SYQJTR4PB43C8PD98
│   ├── chunks
│   │   └── 000001
│   ├── tombstones
│   ├── index
│   └── meta.json
├── 01BKGTZQ1HHWHV8FBJXW1Y3W0K
│   └── meta.json
├── 01BKGV7JC0RY8A6MACW02A2PJD
│   ├── chunks
│   │   └── 000001
│   ├── tombstones
│   ├── index
│   └── meta.json
├── chunks_head
│   └── 000001
└── wal
    ├── 000000002
    └── checkpoint.00000001
        └── 00000000
```

Note that a limitation of local storage is that it is not clustered or
replicated. Thus, it is not arbitrarily scalable or durable in the face of
drive or node outages and should be managed like any other single node
database. With proper architecture, it is possible to retain years of
data in local storage.

[Snapshots](https://prometheus.io/docs/prometheus/latest/querying/api/#snapshot) are recommended for backups. Backups
made without snapshots run the risk of losing data that was recorded since
the last TSDB block was created, which typically happens every two hours,
covering the last three hours of samples. Excluding the WAL files (the
`chunks_head/`, `wal/`, and `wbl/` directories in `storage.tsdb.path`)
on backup or restore will ensure a coherent backup, in any case, at the
cost of losing the time range covered by the WAL files.

Alternatively, external storage may be used via the
[remote read/write APIs](https://prometheus.io/docs/operating/integrations/#remote-endpoints-and-storage).
Careful evaluation is required for these systems as they vary greatly in durability,
performance, and efficiency.

For further details on file format, see [TSDB format](https://github.com/prometheus/prometheus/blob/release-3.17/tsdb/docs/format/README.md).

### Compaction

The initial two-hour blocks are eventually compacted into longer blocks in the background.

Compaction will create larger blocks containing data spanning up to 10% of the retention time,
or 31 days, whichever is smaller. Because both the source blocks and the new compacted block
must coexist on disk, on-disk size can briefly exceed `storage.tsdb.retention.size`; the
excess is released when the next retention cleanup removes the source blocks.

### Operational aspects

Prometheus has several flags that configure local storage. The most important are:

- `--storage.tsdb.path`: Where Prometheus writes its database. Defaults to `data/`.
- `--storage.tsdb.retention.time`: How long to retain samples in storage. If neither
this flag nor `storage.tsdb.retention.size` is set, the retention time defaults to
`15d`. Supported units: y, w, d, h, m, s, ms.
- `--storage.tsdb.retention.size`: The maximum number of bytes of storage blocks to retain.
The oldest data will be removed first. Defaults to `0` or disabled. Units supported:
B, KB, MB, GB, TB, PB, EB. Ex: "512MB". Based on powers-of-2, so 1KB is 1024B. Only
the persistent blocks are deleted to honor this retention although WAL and m-mapped
chunks are counted in the total size. So the minimum requirement for the disk is the
peak space taken by the `wal` (the WAL and Checkpoint) and `chunks_head`
(m-mapped Head chunks) directory combined (peaks every 2 hours).
- `--storage.tsdb.wal-compression`: Enables compression of the write-ahead log (WAL).
Depending on your data, you can expect the WAL size to be halved with little extra
CPU load. This flag was introduced in 2.11.0 and enabled by default in 2.20.0.
Note that once enabled, downgrading Prometheus to a version below 2.11.0 will
require deleting the WAL.

Prometheus stores an average of only 1-2 bytes per sample. Thus, to plan the
capacity of a Prometheus server, you can use the rough formula:

```
needed_disk_space = retention_time_seconds * ingested_samples_per_second * bytes_per_sample
```

To lower the rate of ingested samples, you can either reduce the number of
time series you scrape (fewer targets or fewer series per target), or you
can increase the scrape interval. However, reducing the number of series is
likely more effective, due to compression of samples within a series.

If your local storage becomes corrupted to the point where Prometheus will not
start it is recommended to backup the storage directory and restore the
corrupted block directories from your backups. If you do not have backups the
last resort is to remove the corrupted files. For example you can try removing
individual block directories or the write-ahead-log (WAL) files. Note that this
means losing the data for the time range those blocks or WAL covers.

> **CAUTION**: Non-POSIX compliant filesystems are not supported for Prometheus'
> local storage as unrecoverable corruptions may happen. NFS filesystems
> (including AWS's EFS) are not supported. NFS could be POSIX-compliant,
> but most implementations are not. It is strongly recommended to use a
> local filesystem for reliability.

If both time and size retention policies are specified, whichever triggers first
will be used.

Expired block cleanup happens in the background. It may take up to two hours
to remove expired blocks. Blocks must be fully expired before they are removed.

### Right-Sizing Retention Size

If you are utilizing `storage.tsdb.retention.size` to set a size limit, you
will want to consider the right size for this value relative to the storage you
have allocated for Prometheus. It is wise to reduce the retention size to provide
a buffer, ensuring that older entries will be removed before the allocated storage
for Prometheus becomes full.

At present, we recommend setting the retention size to, at most, 80-85% of your
allocated Prometheus disk space. The remaining 15-20% buffer covers the temporary
extra space required by in-progress compactions (see [Compaction](https://prometheus.io/docs/prometheus/latest/storage/#compaction)),
which keep both the source blocks and the newly compacted block on disk at the
same time before the old blocks are removed.
