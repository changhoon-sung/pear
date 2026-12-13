"""Isolated integration checks. Run after building pear-daemon."""
import sqlite3
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("migrate-steno").resolve()
DAEMON = SCRIPT.parents[1] / "daemon/.build/release/pear-daemon"


class MigrationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.source = Path(temp.name) / "old.sqlite"
        self.target = self.source.parent / "Pear" / "pear.sqlite"
        subprocess.run([DAEMON, "prepare-db", "--db-path", self.source], check=True)
        db = self.writer = sqlite3.connect(self.source)
        self.addCleanup(db.close)
        # Simulate the last Steno schema with uncheckpointed records in the WAL.
        db.executescript("""
            DROP TABLE recording_pause;
            ALTER TABLE sessions DROP COLUMN location_name;
            DROP TRIGGER publish_final;
            DROP TABLE transcript_feed;
            DROP TABLE archive_passages;
            DROP TABLE audio_chunks;
            DROP INDEX archive_by_time;
            DROP INDEX archive_by_speaker;
            DELETE FROM grdb_migrations WHERE identifier LIKE '20261212%';
            PRAGMA wal_checkpoint(TRUNCATE);
            PRAGMA wal_autocheckpoint = 0;
            INSERT INTO sessions(id,locale,startedAt,status,createdAt)
                VALUES ('s','en-US',1,'completed',1);
            INSERT INTO segments(id,sessionId,text,startedAt,endedAt,sequenceNumber,
                                 createdAt,captured_at,speaker_id,source)
                VALUES ('x','s','private fixture',1,2,1,2,1,'one','systemAudio');
        """)

    def migrate(self, daemon=DAEMON):
        return subprocess.run([SCRIPT, "--source", self.source, "--destination",
                               self.target, "--daemon", daemon],
                              capture_output=True, text=True)

    def test_preserves_wal_and_refuses_rerun(self):
        result = self.migrate()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("private fixture", result.stdout + result.stderr)
        self.assertEqual(self.target.stat().st_mode & 0o777, 0o600)
        db = sqlite3.connect(self.target)
        self.addCleanup(db.close)
        self.assertEqual(db.execute("SELECT * FROM segments").fetchall(),
                         self.writer.execute("SELECT * FROM segments").fetchall())
        self.assertEqual(db.execute("SELECT * FROM transcript_feed").fetchall(), [(1, "x")])
        self.assertEqual(self.writer.execute("SELECT COUNT(*) FROM grdb_migrations").fetchone(), (7,))
        with db:
            db.execute("UPDATE segments SET text='new content'")
        self.assertNotEqual(self.migrate().returncode, 0)
        self.assertEqual(db.execute("SELECT text FROM segments").fetchone(), ("new content",))

    def test_active_session(self):
        with self.writer:
            self.writer.execute("UPDATE sessions SET status='active'")
        self.assertNotEqual(self.migrate().returncode, 0)
        self.assertFalse(self.target.exists())

    def test_failed_or_missing_upgrades_do_not_publish(self):
        for daemon in ("/usr/bin/false", "/usr/bin/true"):
            self.assertNotEqual(self.migrate(daemon).returncode, 0)
            self.assertEqual(list(self.target.parent.iterdir()), [])

    def test_sidecar_collision(self):
        self.target.parent.mkdir()
        Path(str(self.target) + "-wal").touch()
        self.assertNotEqual(self.migrate().returncode, 0)
        self.assertFalse(self.target.exists())


if __name__ == "__main__":
    unittest.main()
