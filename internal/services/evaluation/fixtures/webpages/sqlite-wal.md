Saved from: https://www.sqlite.org/wal.html
Retrieved: 2026-12-14
Copyright: SQLite Authors. License: Public Domain (https://www.sqlite.org/copyright.html).
Excerpt: Section 3 "Activating And Configuring WAL Mode" and 3.1 "Automatic Checkpoint"

# 3\. Activating And Configuring WAL Mode

An SQLite database connection defaults to
[journal\_mode=DELETE](https://www.sqlite.org/pragma.html#pragma_journal_mode). To convert to WAL mode, use the
following pragma:

> ```
> PRAGMA journal_mode=WAL;
> ```

The journal\_mode pragma returns a string which is the new journal mode.
On success, the pragma will return the string " `wal`". If
the conversion to WAL could not be completed (for example, if the [VFS](https://www.sqlite.org/vfs.html)
does not support the necessary shared-memory primitives) then the
journaling mode will be unchanged and the string returned from the
primitive will be the prior journaling mode (for example " `delete`").

## 3.1. Automatic Checkpoint

By default, SQLite will automatically checkpoint whenever a [COMMIT](https://www.sqlite.org/lang_transaction.html)
occurs that causes the WAL file to be 1000 pages or more in size, or when the
last database connection on a database file closes. The default
configuration is intended to work well for most applications.
But programs that want more control can force a checkpoint
using the [wal\_checkpoint pragma](https://www.sqlite.org/pragma.html#pragma_wal_checkpoint) or by calling the
[sqlite3\_wal\_checkpoint()](https://www.sqlite.org/c3ref/wal_checkpoint.html) C interface. The automatic checkpoint
threshold can be changed or automatic checkpointing can be completely
disabled using the [wal\_autocheckpoint pragma](https://www.sqlite.org/pragma.html#pragma_wal_autocheckpoint) or by calling the
[sqlite3\_wal\_autocheckpoint()](https://www.sqlite.org/c3ref/wal_autocheckpoint.html) C interface. A program can also
use [sqlite3\_wal\_hook()](https://www.sqlite.org/c3ref/wal_hook.html) to register a callback to be invoked whenever
any transaction commits to the WAL. This callback can then invoke
[sqlite3\_wal\_checkpoint()](https://www.sqlite.org/c3ref/wal_checkpoint.html) or [sqlite3\_wal\_checkpoint\_v2()](https://www.sqlite.org/c3ref/wal_checkpoint_v2.html) based on whatever
criteria it thinks is appropriate. (The automatic checkpoint mechanism
is implemented as a simple wrapper around [sqlite3\_wal\_hook()](https://www.sqlite.org/c3ref/wal_hook.html).)

## 3.2. Application-Initiated Checkpoints

An application can initiate a checkpoint using any writable database
connection on the database simply by invoking
[sqlite3\_wal\_checkpoint()](https://www.sqlite.org/c3ref/wal_checkpoint.html) or [sqlite3\_wal\_checkpoint\_v2()](https://www.sqlite.org/c3ref/wal_checkpoint_v2.html).
There are three subtypes of checkpoints that vary in their aggressiveness:
PASSIVE, FULL, and RESTART. The default checkpoint style is PASSIVE, which
does as much work as it can without interfering with other database
connections, and which might not run to completion if there are
concurrent readers or writers.
All checkpoints initiated by [sqlite3\_wal\_checkpoint()](https://www.sqlite.org/c3ref/wal_checkpoint.html) and
by the automatic checkpoint mechanism are PASSIVE. FULL and RESTART
checkpoints try harder to run the checkpoint to completion and can only
be initiated by a call to [sqlite3\_wal\_checkpoint\_v2()](https://www.sqlite.org/c3ref/wal_checkpoint_v2.html). See the
[sqlite3\_wal\_checkpoint\_v2()](https://www.sqlite.org/c3ref/wal_checkpoint_v2.html) documentation for additional information
on FULL and RESET checkpoints.

## 3.3. Persistence of WAL mode

Unlike the other journaling modes,
[PRAGMA journal\_mode=WAL](https://www.sqlite.org/pragma.html#pragma_journal_mode) is
