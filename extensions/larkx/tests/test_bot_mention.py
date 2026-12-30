"""Exercise live bot mentions without a Feishu connection."""
import json
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

from test_connector import Backend, Hub, message
from larkx_persona.connector import Connector
from larkx_persona.hooks import Hooks, SIGNATURE_HEADER, TIMESTAMP_HEADER, parse_mention_targets, sign
from larkx_persona.main import Plugin
from larkx_persona.real import RealBackend, SendRejectedError
from larkx_persona.store import Store

OWNER = "7000000000000000001"
BOT = "7300000000000000001"
CHAT = "7200000000000000001"
MSG = "7400000000000000001"
APP = "cli_test_bot"


class MentionHub(Hub):
    def __init__(self):
        super().__init__()
        self.wakes = []
        self.identities = []
        self.app = APP

    def call(self, method, params):
        if method == "channel.feishu_bot_identity":
            self.identities.append(params)
            return {"app_id": self.app}
        if method == "channel.feishu_bot_wake":
            self.wakes.append(params["wake"])
            return {}
        return super().call(method, params)


class BotMentionTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.hub = MentionHub()
        self.backend = Backend()
        self.real = RealBackend(tmp.name, "", "feishu")
        self.real._api_call = mock.Mock(side_effect=self.rpc)
        self.real._membership_write = mock.Mock()
        self.backend.bot_identities = self.real.bot_identities
        self.backend.bot_chat = self.real.bot_chat
        self.backend.bot_in_chat = self.real.bot_in_chat
        self.backend.invite_bot = self.real.invite_bot
        self.member = [True]
        self.is_bot = True
        self.settings = {"addMemberPermissionSetting": 1, "addMemberApplySetting": 1}
        self.owner = OWNER
        self.open_chat = "oc_test"
        self.is_admin = False
        self.c = Connector(self.backend, Store(str(Path(tmp.name) / "larkx.db")), self.hub)
        self.assertIs(self.c.bot_mention_wake, False)
        self.c.bot_mention_wake = True
        self.c._account_id, self.c._signed_in = OWNER, True
        self.addCleanup(self.c.close)

    def rpc(self, method, params):
        if method == "chatters.PullChattersByIdsRequest":
            return {"chatters": {BOT: {"type": 2 if self.is_bot else "USER", "name": "Same name"}},
                    "botInfo": {int(BOT): {"appStatus": {"cliId": APP}}}}
        if method == "chats.PullChatsByIdsRequest":
            return {"chats": {1: {"id": int(CHAT), "type": "GROUP", "name": "Private group name",
                                  "openChatId": self.open_chat, "ownerId": self.owner,
                                  "isAdmin": self.is_admin, "chatEntitySetting": self.settings}}}
        if method == "chats.CheckChattersInChatRequest":
            value = self.member.pop(0) if len(self.member) > 1 else self.member[0]
            return {"chatters": {BOT: value}}
        raise AssertionError(method)

    def event(self, text="@[Test bot] Read this", **overrides):
        m = message(MSG, CHAT, 2, sender=OWNER, text=text, kind="group", parent="7400000000000000000",
                    at=round(time.time(), 3))
        m["mentions"] = [{"id": BOT, "start": 0, "end": 11, "label": "@[Test bot]"}]
        m.update(overrides)
        return m

    def live(self, m):
        self.c._on_live(m)
        with self.c._worker_lock:
            workers = list(self.c._workers)
        for worker in workers:
            worker.join(3)
            self.assertFalse(worker.is_alive())

    def test_initialize_requires_explicit_opt_in(self):
        manifest = {"id": "larkx", "version": "0.32.0", "contributes": {}}
        self.member = [False]
        for config, enabled in (({}, False), ({"bot_mention_wake": False}, False),
                                ({"bot_mention_wake": "true"}, False), ({"bot_mention_wake": True}, True)):
            with self.subTest(config=config), tempfile.TemporaryDirectory() as data_dir:
                plugin = Plugin(manifest, lambda *_: self.backend)
                plugin.peer = self.hub
                with mock.patch.object(Connector, "start"):
                    plugin.initialize({"protocol": 1, "extension": {"data_dir": data_dir}, "config": config})
                try:
                    self.assertIs(plugin.connector.bot_mention_wake, enabled)
                    if not config:
                        plugin.connector._account_id, plugin.connector._signed_in = OWNER, True
                        plugin.connector._on_live(self.event())
                        self.real._api_call.assert_not_called()
                        self.real._membership_write.assert_not_called()
                        self.assertEqual(self.hub.identities, [])
                        self.assertEqual(self.hub.wakes, [])
                finally:
                    plugin.connector.close()

    def test_already_joined_spans_real_bot_and_duplicate(self):
        m = self.event("@[Test bot] /read Read this")
        self.c.on_message(message(m["parent"], CHAT, 1, text="Earlier detail", kind="group", at=m["at"] - 1))
        self.live(m)
        self.live(m)
        self.real._api_call.assert_any_call("chatters.PullChattersByIdsRequest", {"chatterIds": [BOT], "needBotInfo": True})
        self.real._membership_write.assert_not_called()
        self.assertEqual(len(self.hub.wakes), 1)
        w, = self.hub.wakes
        self.assertEqual((w["question"], w["open_chat_id"], w["invite_status"], w["invited"]),
                         ("Read this", "oc_test", "already_in_chat", False))
        self.assertEqual(w["create_time_ms"], round(m["at"] * 1000))
        self.assertIn("Earlier detail", w["quote"])
        self.assertIn("Earlier detail", w["context"])
        self.assertTrue(self.c.store.claimed("bot-mention:" + MSG))

    def test_invite_once_and_check_membership_again(self):
        self.member = [False, True]
        self.live(self.event())
        self.real._membership_write.assert_called_once_with("chats.PutChatChatterRequest", {
            "chatId": CHAT, "chatterIds": [BOT], "isInviteAtChatters": True})
        self.assertEqual(self.real._api_call.call_args_list.count(mock.call(
            "chats.CheckChattersInChatRequest", {"chatId": CHAT, "chatterIds": [BOT]})), 2)
        w, = self.hub.wakes
        self.assertEqual((w["invite_status"], w["invited"]), ("joined", True))

    def test_approval_stops_before_join_confirmation_and_context(self):
        self.member = [False]
        self.open_chat = ""
        self.settings["addMemberApplySetting"] = "NEED_APPLY"
        self.live(self.event())
        self.real._membership_write.assert_called_once_with("chats.PutAddChatChatterApplyRequest", {
            "chatId": CHAT, "chatterIds": [BOT], "ways": 2, "inviterId": OWNER})
        w, = self.hub.wakes
        self.assertEqual(w["invite_status"], "pending_approval")
        self.assertEqual(w["open_chat_id"], "")
        self.assertNotIn("context", w)
        self.assertNotIn("images", w)

    def test_only_group_owner_may_invite_when_restricted(self):
        self.member = [False]
        self.settings["addMemberPermissionSetting"] = 2
        self.owner = "7000000000000000002"
        self.live(self.event())
        self.real._membership_write.assert_not_called()
        self.assertEqual(self.hub.wakes[0]["invite_status"], "restricted")

    def test_invite_transport_failure_is_never_retried(self):
        self.member = [False]
        self.real._membership_write.side_effect = RuntimeError("HTTP 503")
        with mock.patch.object(self.c, "_log") as log:
            self.live(self.event())
        log.assert_any_call("bot mention: membership_action_failed err=RuntimeError status=")
        log.assert_any_call("bot mention: membership_done status=restricted")
        self.assertNotIn("HTTP 503", str(log.call_args_list))
        self.assertEqual(self.real._membership_write.call_count, 1)
        self.assertEqual(self.hub.wakes[0]["invite_status"], "restricted")

    def test_join_with_picker_and_no_open_id_before_or_after_join(self):
        self.member = [False, False, False, False, True]
        self.open_chat = ""
        self.owner = "7000000000000000002"
        self.settings["addMemberPermissionSetting"] = "ONLY_OWNER"
        self.is_admin = True
        with mock.patch.object(self.c._close_event, "wait", return_value=False) as wait, \
                mock.patch.object(self.c, "_log") as log:
            self.live(self.event())
        self.assertEqual(wait.call_args_list, [mock.call(delay) for delay in (0, 0.25, 0.5, 1.0)])
        params = {"chatId": CHAT, "chatterIds": [BOT], "isInviteAtChatters": True}
        self.assertEqual(self.real._membership_write.call_args_list, [
            mock.call("chats.PutChatChatterRequest", params),
            mock.call("chats.PutChatChatterRequest", {
                **params, "pickEntities": [{"pickType": 1, "pickIds": [BOT]}]}),
        ])
        self.assertEqual(self.real._api_call.call_args_list.count(mock.call(
            "chats.PullChatsByIdsRequest", {"chatIds": [CHAT]})), 2)
        self.assertTrue(all("open_chat_id" not in params for params in self.hub.identities))
        wake, = self.hub.wakes
        self.assertEqual((wake["invite_status"], wake["invited"], wake["open_chat_id"], wake["chat_name"],
                          wake["owner_is_chat_owner"]), ("joined", True, "", "Private group name", False))
        log.assert_any_call("bot mention: matched wake=True has_group=True has_open_chat=False")
        log.assert_any_call("bot mention: membership in_chat=False approval=1 permission=ONLY_OWNER")
        log.assert_any_call("bot mention: membership_retry with_pick=True")
        log.assert_any_call("bot mention: post_join_open_chat=False")
        log.assert_any_call("bot mention: wake_hub_ok status=joined has_open_chat=False")
        for private in (OWNER, BOT, CHAT, MSG, "Read this", "Private group name"):
            self.assertNotIn(private, str(log.call_args_list))

    def test_open_id_from_membership_receipt(self):
        self.member = [False, True]
        self.open_chat = ""
        self.real._membership_write.return_value = {"chat": {"openChatId": "oc_receipt"}}
        self.live(self.event())
        wake, = self.hub.wakes
        self.assertEqual((wake["open_chat_id"], wake["owner_is_chat_owner"]), ("oc_receipt", True))
        self.assertEqual(self.real._api_call.call_args_list.count(mock.call(
            "chats.PullChatsByIdsRequest", {"chatIds": [CHAT]})), 1)

    def test_reads_open_id_and_name_after_join(self):
        self.member = [False, True]
        self.backend.bot_chat = mock.Mock(side_effect=[
            {"kind": "group", "owner_id": OWNER},
            {"kind": "group", "name": "New group name", "open_chat_id": "oc_after_join"},
        ])
        self.live(self.event())
        wake, = self.hub.wakes
        self.assertEqual((wake["open_chat_id"], wake["chat_name"], wake["owner_is_chat_owner"]),
                         ("oc_after_join", "New group name", True))

    def test_lookup_and_wake_failures_log_only_error_types(self):
        self.backend.bot_chat = mock.Mock(side_effect=ValueError("Private group name"))
        hub_call = self.hub.call

        def fail_wake(method, params):
            if method == "channel.feishu_bot_wake":
                raise RuntimeError("private-test-token")
            return hub_call(method, params)

        with mock.patch.object(self.hub, "call", side_effect=fail_wake), mock.patch.object(self.c, "_log") as log:
            self.live(self.event())
        log.assert_any_call("bot mention: chat_lookup_failed err=ValueError")
        log.assert_any_call("bot mention: post_join_lookup_failed err=ValueError")
        log.assert_any_call("bot mention: post_join_open_chat=False")
        log.assert_any_call("bot mention: wake_hub_failed err=RuntimeError")
        self.assertNotIn("Private group name", str(log.call_args_list))
        self.assertNotIn("private-test-token", str(log.call_args_list))

    def test_rejected_identity_never_invites(self):
        self.open_chat = ""
        self.member = [False]
        self.hub.app = "cli_other"
        # A previous pairing cache entry allows the mention to reach the fresh identity check.
        self.c._paired_bot_cache = (self.c._account_gen, time.monotonic() + 10, APP)
        with mock.patch.object(self.c, "_log") as log:
            self.live(self.event())
        log.assert_any_call("bot mention: hub_identity_rejected has_open_chat=False")
        self.real._membership_write.assert_not_called()
        self.assertEqual(self.hub.wakes, [])

    def test_only_owner_live_structured_bot_mentions_trigger(self):
        cases = (
            {"mentions": []},
            {"sender": "7000000000000000002"},
            {"history_only": 1},
            {"at": time.time() - 3600},
            {"recalled": True},
            {"deleted": True},
            {"at_all": True},
            {"mentions": [{"id": OWNER, "start": 0, "end": 11, "label": "@[Test bot]"}]},
            {"text": "@[Test bot] Read this\n" + self.c.suffix},
            {"mentions": [{"id": BOT, "start": 1, "end": 11, "label": "@[Test bot]"}]},
        )
        for i, overrides in enumerate(cases):
            self.live(self.event(id=str(int(MSG) + i), **overrides))
        self.is_bot = False
        self.c._account_gen += 1
        self.live(self.event(id=str(int(MSG) + len(cases))))
        self.assertEqual(self.hub.wakes, [])
        self.real._membership_write.assert_not_called()

    def test_native_ai_and_topics_commands_do_not_wake(self):
        self.live(self.event("@[Test bot] /ai explain"))
        self.live(self.event("@[Test bot] /topics on", id=str(int(MSG) + 1)))
        self.assertEqual(self.hub.wakes, [])
        self.real._membership_write.assert_not_called()

    def test_mention_hook_uses_signed_delivery_and_existing_retry_and_context(self):
        calls, done = [], threading.Event()

        def post(url, body, headers, timeout):
            calls.append((url, body, headers))
            if len(calls) == 1:
                return 503
            done.set()
            return 200

        self.c.bot_mention_wake = False
        self.c.hooks = Hooks(secret="test-signing-value", context=2, post=post, sleep=lambda _: None,
                             clock=lambda: 123, environ={"PERSONA_EXTENSION_SANDBOXED": "1"},
                             mention_targets=[json.dumps({"app_id": APP, "url": "http://127.0.0.1:8080/hook"}),
                                              {"chatter_id": BOT, "url": "http://127.0.0.1:8080/hook"}])
        m = self.event()
        self.c.on_message(message(m["parent"], CHAT, 1, text="Quote", kind="group", at=m["at"] - 1))
        self.live(m)
        self.assertTrue(done.wait(2))
        url, body, headers = calls[-1]
        self.assertEqual(len(calls), 2)
        self.assertEqual(calls[0][1], body)
        self.assertEqual(url, "http://host.persona.internal:8080/hook")
        self.assertEqual(headers[SIGNATURE_HEADER], sign("test-signing-value", headers[TIMESTAMP_HEADER], body))
        payload = json.loads(body)
        self.assertEqual((payload["trigger"], payload["question"], payload["sender"], payload["open_chat_id"]),
                         ("mention", "Read this", OWNER, "oc_test"))
        self.assertEqual(payload["bot"], {"app_id": APP, "chatter_id": BOT})
        self.assertEqual(payload["message"]["id"], MSG)
        self.assertEqual(payload["quote"]["text"], "Quote")
        self.assertEqual(payload["context"][0]["text"], "Quote")
        self.assertEqual(self.hub.identities, [])
        self.assertEqual(self.hub.wakes, [])

    def test_remote_mention_hook_uses_the_configured_egress_origin(self):
        first = {"app_id": APP, "url": "https://example.com/mention"}
        second = {"chatter_id": BOT, "url": "https://other.example.com/mention"}
        self.assertEqual(parse_mention_targets([first, second], "https://example.com:443/command"), {APP: first["url"]})
        self.assertEqual(parse_mention_targets([first]), {})
        self.assertEqual(Hooks(mention_targets=[first], url=first["url"]).mention_targets, {})

    def test_pinned_membership_write_checks_rejected_packet_and_sends_once(self):
        try:
            from larkx.proto import gateway, proto_pb2
        except ImportError:
            self.skipTest("needs the pinned LarkAgentX protobuf definitions")
        self.real._membership_write = RealBackend._membership_write.__get__(self.real)
        self.real._client = mock.Mock()
        self.real._client._gateway_post.return_value = proto_pb2.Packet(status=403, payload=b"refused").SerializeToString()
        with self.assertRaises(SendRejectedError):
            self.real.invite_bot(CHAT, BOT, OWNER, approval=True)
        self.real._client._gateway_post.assert_called_once()
        packet = self.real._client._gateway_post.call_args.args[0]
        cmd, request, _ = gateway.resolve_cmd("chats.PutAddChatChatterApplyRequest")
        self.assertEqual(packet.cmd, cmd)
        body = request.FromString(packet.payload)
        self.assertEqual((body.ways, body.inviterId, list(body.chatterIds)), (2, OWNER, [BOT]))

    def test_pinned_join_retries_rejection_and_decodes_chat(self):
        try:
            from larkx.proto import gateway, proto_pb2
        except ImportError:
            self.skipTest("needs the pinned LarkAgentX protobuf definitions")
        cmd, request, response = gateway.resolve_cmd("chats.PutChatChatterRequest")
        receipt = response(chat={"openChatId": "oc_joined"})
        self.real._membership_write = RealBackend._membership_write.__get__(self.real)
        self.real._client = mock.Mock()
        self.real._client._gateway_post.side_effect = [
            proto_pb2.Packet(status=403).SerializeToString(),
            proto_pb2.Packet(payload=receipt.SerializeToString()).SerializeToString(),
        ]
        self.assertEqual(self.real.invite_bot(int(CHAT), int(BOT), OWNER, approval=False)["open_chat_id"], "oc_joined")
        self.assertEqual(self.real._client._gateway_post.call_count, 2)
        for i, call in enumerate(self.real._client._gateway_post.call_args_list):
            packet = call.args[0]
            self.assertEqual(packet.cmd, cmd)
            body = request.FromString(packet.payload)
            self.assertEqual((body.chatId, list(body.chatterIds), body.isInviteAtChatters), (CHAT, [BOT], True))
            self.assertEqual([(p.pickType, list(p.pickIds)) for p in body.pickEntities], [(1, [BOT])] if i else [])
