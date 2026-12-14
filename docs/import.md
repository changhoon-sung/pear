# Import an existing archive

Run this once before opening Pear for the first time. Quit the previous recorder and install Python 3 if needed. From the project root, run the following commands.

```sh
make install
scripts/migrate-steno
```

The importer reads `~/Library/Application Support/Steno/steno.sqlite` and creates `~/Library/Application Support/Pear/pear.sqlite`. It leaves the source untouched and refuses to overwrite an existing destination or import an active recording.

The importer uses SQLite backup to include committed changes in the write-ahead log. It upgrades a private copy and verifies the database, sessions, segments, topics, and summaries before placing it in the Pear directory. Settings and credentials stay with the old installation. Only sessions with saved audio have recordings to export.

After verification, [start Pear and connect your agent](../README.md#get-started).
