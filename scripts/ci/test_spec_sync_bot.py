"""Tests for the spec-sync bot's handling of untrusted upstream text.

Run: python3 -m unittest discover -s scripts/ci -p 'test_*.py'
"""
import hashlib
import os
import sys
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import spec_sync_bot  # noqa: E402
from spec_sync_bot import fenced, inert  # noqa: E402


class Inert(unittest.TestCase):
    def test_closing_keywords_and_references(self):
        text = inert("Fixes #12, closes owner/repo#3, resolved https://github.com/o/r/issues/4")
        for live in ("Fixes #", "closes owner", "resolved https", "#12", "#3"):
            self.assertNotIn(live, text)

    def test_mentions(self):
        self.assertNotIn("@org", inert("ping @org/team"))

    def test_html_comment_and_control_characters(self):
        text = inert("<!-- hide \x1b[31m‮")
        self.assertNotIn("<!--", text)
        self.assertNotIn("\x1b", text)
        self.assertNotIn("‮", text)

    def test_ordinary_text_is_untouched(self):
        for text in ("a fixed-width field", "closes the stream", "line one\nline two", "user@example.com"[:4]):
            self.assertEqual(inert(text), text)


class Fenced(unittest.TestCase):
    def test_text_cannot_close_the_fence(self):
        block = fenced("before\n````\nCloses #77")
        fence = block.split("\n", 1)[0]
        self.assertGreater(len(fence), 4)
        self.assertTrue(block.endswith("\n" + fence))


class Handover(unittest.TestCase):
    def comment(self, existing):
        calls = []

        def fake_gh(*args, check=True):
            calls.append(args)
            return existing if args[:2] == ("issue", "view") else ""
        with mock.patch.object(spec_sync_bot, "gh", fake_gh), \
                mock.patch.object(spec_sync_bot, "gh_json", lambda *a: [{"number": 215}]):
            spec_sync_bot.reconcile_comment("abc123", "f00d", ["the tests failed"])
        return [c for c in calls if c[:2] == ("issue", "comment")]

    def test_marker_names_the_change_and_the_spec(self):
        posted = self.comment("")
        self.assertEqual(len(posted), 1)
        self.assertIn("<!-- spec-sync-bot reconcile delta: abc123 spec: f00d -->", posted[0][-1])

    def test_once_per_change(self):
        self.assertEqual(self.comment("<!-- spec-sync-bot reconcile delta: abc123 spec: f00d -->"), [])


class Followups(unittest.TestCase):
    def file(self, followups, existing=""):
        calls = []

        def fake_gh(*args, check=True):
            calls.append(args)
            return existing if args[:2] == ("issue", "list") else ""
        with mock.patch.object(spec_sync_bot, "gh", fake_gh):
            spec_sync_bot.file_followups(followups, pr="12")
        return [c for c in calls if c[:2] == ("issue", "create")]

    def test_each_follow_up_is_filed_once(self):
        old = f"<!-- cli-followup: {hashlib.sha256(b'already filed').hexdigest()[:16]} -->"
        created = self.file(["already filed", "`widgets create`: add a\nflag"], existing=old)
        self.assertEqual(len(created), 1)
        args = created[0]
        self.assertEqual(args[args.index("--title") + 1], "Follow-up: widgets create: add a flag")
        self.assertIn("in #12", args[args.index("--body") + 1])

    def test_title_stays_inert_without_backticks(self):
        created = self.file([inert("`widgets create`: `@octocat` and fixes `#12`")])
        title = created[0][created[0].index("--title") + 1]
        self.assertNotIn("@octocat", title)
        self.assertNotIn("#12", title)

    def test_nothing_to_file(self):
        self.assertEqual(self.file([]), [])


if __name__ == "__main__":
    unittest.main()


class SkillMarker(unittest.TestCase):
    def bump(self, text, version="v9.9.9"):
        import tempfile
        with tempfile.NamedTemporaryFile("w+", suffix=".md", delete=False) as f:
            f.write(text)
        self.addCleanup(os.unlink, f.name)
        with mock.patch.object(spec_sync_bot, "SKILL", f.name):
            spec_sync_bot.bump_skill_marker(version, ["Note."], False)
        return open(f.name).read()

    def test_keeps_newest_three_highlights(self):
        old = "".join(f">\n> v1.{i}.0 (patch) highlights: old {i}.\n" for i in (4, 3, 2, 1))
        text = "# Skill\n\n> **Docs synced to CLI v1.4.0** (marker)\n" + old + "\n## Next\n"
        out = self.bump(text)
        self.assertIn("> **Docs synced to CLI v9.9.9** (marker)\n>\n> v9.9.9 (patch) highlights: field-only spec sync. Note.\n>\n> v1.4.0", out)
        self.assertIn("v1.3.0", out)
        self.assertNotIn("v1.2.0", out)
        self.assertNotIn("v1.1.0", out)
        self.assertTrue(out.endswith("old 3.\n\n## Next\n"))

    def test_few_highlights_and_marker_at_end_of_file(self):
        out = self.bump("> **Docs synced to CLI v1.0.0**")
        self.assertEqual(out, "> **Docs synced to CLI v9.9.9**\n>\n> v9.9.9 (patch) highlights: field-only spec sync. Note.")

    def test_non_highlight_lines_are_kept(self):
        out = self.bump("> **Docs synced to CLI v1.0.0**\n>\n> Read the gotchas first.\n>\n> v1.0.0 (patch) highlights: a.\n")
        self.assertIn("> Read the gotchas first.\n>\n> v9.9.9", out)
        self.assertIn("v1.0.0 (patch) highlights: a.", out)
