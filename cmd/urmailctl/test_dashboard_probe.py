import json
import unittest
from unittest.mock import MagicMock, patch

import dashboard_probe as probe


class DashboardProbeTests(unittest.TestCase):
    def test_observation_requires_full_healthy_scrape_history(self):
        now = 7210
        live = [{"metric": {"__name__": "up", "instance": "mock", "job": "urmaild"}}]
        history = [{"metric": {"instance": "mock", "job": "urmaild"},
                    "values": [[t, "1"] for t in range(3610, now + 1, 30)]}]
        probe.stable_scrapes(live, history, now)
        values = history[0]["values"]
        for name, target, samples in [
            ("gap", "mock", values[:30] + values[31:]),
            ("short", "mock", values[5:]),
            ("down", "mock", values[:10] + [[values[10][0], "0"]] + values[11:]),
            ("target", "other", values),
        ]:
            with self.subTest(name=name), self.assertRaises(probe.ProbeFailure):
                probe.stable_scrapes(live, [{"metric": {"instance": target, "job": "urmaild"}, "values": samples}], now)

    def test_mail_readback_uses_only_the_unique_synthetic_message(self):
        qa = {"QA_MBOX_EMAIL": "isolated@example.test", "QA_MBOX_PASSWORD": "dummy"}
        imap, smtp = MagicMock(), MagicMock()
        imap.login.return_value = imap.select.return_value = ("OK", [])
        marker = "f" * 32
        imap.uid.side_effect = [("OK", [b"7"]), ("OK", [(b"", marker.encode())])]
        smtp.send_message.return_value = {}
        smtp.mail.return_value = (250, b"OK")
        smtp.rcpt.return_value = (550, b"unknown")
        with patch.object(probe, "LocalIMAP") as client, patch.object(probe, "LocalSMTP") as sender, patch.object(probe.uuid, "uuid4") as uid:
            client.return_value.__enter__.return_value = imap
            sender.return_value.__enter__.return_value = smtp
            uid.return_value.hex = marker
            probe.mail_probe(qa, False)
            smtp.send_message.assert_not_called()
            smtp.login.assert_not_called()
            imap.uid.assert_not_called()
            probe.mail_probe(qa, True)
        imap.select.assert_called_with("INBOX", readonly=True)
        imap.login.assert_called_with(qa["QA_MBOX_EMAIL"], qa["QA_MBOX_PASSWORD"])
        smtp.login.assert_called_once_with(qa["QA_MBOX_EMAIL"], qa["QA_MBOX_PASSWORD"])
        smtp.starttls.assert_called_once()
        msg = smtp.send_message.call_args.args[0]
        self.assertEqual(msg["To"], qa["QA_MBOX_EMAIL"])
        self.assertEqual(msg["From"], msg["To"])
        self.assertEqual(imap.uid.call_args_list[0].args, ("search", None, "HEADER", "Message-ID", str(msg["Message-ID"])))
        self.assertEqual(imap.uid.call_args_list[1].args, ("fetch", b"7", "(BODY.PEEK[TEXT])"))

    def test_ambiguous_synthetic_search_refuses_to_fetch(self):
        imap = MagicMock()
        imap.login.return_value = imap.select.return_value = ("OK", [])
        imap.uid.return_value = ("OK", [b"7 8"])
        with patch.object(probe, "LocalIMAP") as client, patch.object(probe, "LocalSMTP") as sender:
            client.return_value.__enter__.return_value = imap
            smtp = sender.return_value.__enter__.return_value
            smtp.send_message.return_value = {}
            smtp.mail.return_value = (250, b"OK")
            smtp.rcpt.return_value = (550, b"unknown")
            with self.assertRaisesRegex(probe.ProbeFailure, "unique synthetic message"):
                probe.mail_probe({"QA_MBOX_EMAIL": "isolated@example.test", "QA_MBOX_PASSWORD": "dummy"}, True)
        self.assertEqual(["search"], [call.args[0] for call in imap.uid.call_args_list])

    def test_platform_probe_requires_browser_cookie_and_logs_out(self):
        qa = {"QA_ADMIN_EMAIL": "isolated-admin@example.test", "QA_ADMIN_PASSWORD": "dummy"}
        login = (200, [("Set-Cookie", "urmail_panel_session=t; Secure; HttpOnly")],
                 json.dumps({"token": "t", "is_admin": True, "csrf_token": "c"}).encode())
        results = [login, (200, [], b'{"browser_session_ready":true}'), (200, [], b"grafana grafanaBootData"),
                   (200, [], b'{"id":1}'), (200, [], b"{}")]
        with patch.object(probe, "request", side_effect=results) as request:
            probe.panel(qa, False)
        nav = request.call_args_list[2]
        self.assertEqual(nav.kwargs["headers"]["Cookie"], "urmail_panel_session=t")
        self.assertNotIn("Authorization", nav.kwargs["headers"])
        self.assertEqual(request.call_args_list[-1].args[:2], ("/api/v1/auth/logout", "POST"))
        with patch.object(probe, "request", side_effect=[login, (200, [], b'{"browser_session_ready":false}'), (200, [], b"{}")]) as request:
            with self.assertRaisesRegex(probe.ProbeFailure, "dashboard session readiness"):
                probe.panel(qa, False)
        self.assertEqual(request.call_args_list[-1].args[:2], ("/api/v1/auth/logout", "POST"))
        self.assertEqual(len(request.call_args_list), 3)
