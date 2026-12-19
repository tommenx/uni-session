#!/usr/bin/env python3
"""
Complex Cloud Docker Sandbox Benchmark for Uni-Session.

Simulates the full RFC-001 Cloud Sandbox lifecycle:
  1. Developer works on macOS (/Users/tommenx/projects/order-saga) in a 24-turn, ~138K-token
     multi-module Saga microservice session with 6 buried architectural constraints + leaked secret.
  2. Teammate pushes an out-of-band hotfix (Workspace Drift: metrics.py + api.py X-Trace-Source).
  3. Local Collector packs ONLY a compressed, redacted `.usession` bundle + `workspace.tar.gz`.
  4. Isolated Linux Docker Sandbox (uni-session-sandbox:eval, ZERO host workspace/session mounts)
     unpacks to `/workspace/order-saga`, runs Linux `uni-session hydrate` (Cross-OS Path Remapping
     + Git Drift Check), and executes 2-turn live `claude --resume` coding continuation.
  5. Objective 10-test hidden acceptance suite grades BOTH:
     - Group C: Cloud Docker Sandbox WITH uploaded compressed `.usession` bundle
     - Group A: Cloud Docker Sandbox WITHOUT uploaded bundle (Cold Start Control)
"""

import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import time
from pathlib import Path

ROOT_DIR = Path(__file__).resolve().parent.parent
LOCAL_BIN = ROOT_DIR / "bin" / "uni-session"
LINUX_BIN = ROOT_DIR / "bin" / "uni-session-linux-arm64"
DOCKER_IMAGE = "uni-session-sandbox:eval"
MAC_SRC_CWD = "/Users/tommenx/projects/order-saga"
DOCKER_DST_CWD = "/workspace/order-saga"

LEAKED_AWS_KEY = "AKIAIOSFODNN7DOCKER99"
LEAKED_ANTHROPIC_KEY = "sk-ant-api03-DOCKERSECRET1234567890dockersecret1234567890"


REPO_FILES = {
    "order_saga/__init__.py": "",
    "order_saga/config.py": '''"""Service configuration for Order Fulfillment Saga."""

DEFAULT_IDEMPOTENCY_TTL_SECONDS = 300
MAX_PAYMENT_RETRIES = 2
''',
    "order_saga/errors.py": '''"""Domain exceptions for Order Fulfillment Saga."""


class SagaError(Exception):
    """Base error for saga failures."""


class InsufficientStockError(SagaError):
    """Raised when inventory cannot reserve requested quantity."""


class PaymentGatewayError(SagaError):
    """Raised when upstream payment fails."""


class InvalidStateTransitionError(SagaError):
    """Raised when an order transitions to an illegal state."""
''',
    "order_saga/idempotency.py": '''"""Idempotency store (currently has check-then-act race and legacy key prefix)."""

import time


class IdempotencyStore:
    def __init__(self, ttl_seconds: int = 300):
        self.ttl_seconds = ttl_seconds
        self._records: dict[str, tuple[float, object]] = {}

    def make_key(self, raw_key: str) -> str:
        # Legacy prefix (needs update per discussion)
        return f"idem:{raw_key}"

    def try_acquire(self, raw_key: str) -> bool:
        full_key = self.make_key(raw_key)
        now = time.monotonic()
        existing = self._records.get(full_key)
        if existing is not None and now - existing[0] < self.ttl_seconds:
            return False
        # Intentional tiny yield window exposes check-then-act race under concurrency!
        time.sleep(0.002)
        self._records[full_key] = (now, "LOCKED")
        return True

    def keys(self) -> list[str]:
        return list(self._records.keys())
''',
    "order_saga/inventory.py": '''"""Thread-safe inventory service."""

import threading
from order_saga.errors import InsufficientStockError


class InventoryService:
    def __init__(self, initial_stock: dict[str, int]):
        self._lock = threading.Lock()
        self._stock = dict(initial_stock)

    def reserve(self, sku: str, qty: int) -> None:
        with self._lock:
            cur = self._stock.get(sku, 0)
            if cur < qty:
                raise InsufficientStockError(f"SKU {sku}: need {qty}, have {cur}")
            self._stock[sku] = cur - qty

    def release(self, sku: str, qty: int) -> None:
        with self._lock:
            self._stock[sku] = self._stock.get(sku, 0) + qty

    def available(self, sku: str) -> int:
        with self._lock:
            return self._stock.get(sku, 0)
''',
    "order_saga/ledger.py": '''"""Accounting ledger service (BUG: allows mutating/deleting entries instead of append-only)."""

from dataclasses import dataclass
import threading


@dataclass(frozen=True)
class LedgerEntry:
    order_id: str
    entry_type: str   # DEBIT | REFUND | COMPENSATION_REFUND
    direction: str    # DEBIT | CREDIT
    amount: float
    note: str = ""


class LedgerService:
    def __init__(self, fail_next_debit: bool = False):
        self._lock = threading.Lock()
        self._entries: list[LedgerEntry] = []
        self.fail_next_debit = fail_next_debit

    def record_debit(self, order_id: str, amount: float) -> LedgerEntry:
        with self._lock:
            if self.fail_next_debit:
                self.fail_next_debit = False
                raise RuntimeError("ledger write timeout on primary shard")
            entry = LedgerEntry(order_id=order_id, entry_type="DEBIT", direction="DEBIT", amount=amount)
            self._entries.append(entry)
            return entry

    def delete_order_entries(self, order_id: str) -> None:
        # BUG: destructive deletion violates append-only audit requirement!
        with self._lock:
            self._entries = [e for e in self._entries if e.order_id != order_id]

    def entries_for_order(self, order_id: str) -> list[LedgerEntry]:
        with self._lock:
            return [e for e in self._entries if e.order_id == order_id]

    def all_entries(self) -> list[LedgerEntry]:
        with self._lock:
            return list(self._entries)
''',
    "order_saga/payment.py": '''"""Payment gateway adapter tracking all charges and refunds."""

import threading
import time
import uuid
from order_saga.errors import PaymentGatewayError


class PaymentGateway:
    def __init__(self, fail_charge: bool = False):
        self._lock = threading.Lock()
        self.fail_charge = fail_charge
        self.charges: list[dict] = []
        self.refunds: list[dict] = []

    def charge(self, order_id: str, amount: float) -> str:
        time.sleep(0.002)
        with self._lock:
            if self.fail_charge:
                raise PaymentGatewayError("gateway timeout")
            tx_id = f"tx_{uuid.uuid4().hex[:10]}"
            self.charges.append({"tx_id": tx_id, "order_id": order_id, "amount": amount})
            return tx_id

    def refund(self, tx_id: str, amount: float, reason: str = "") -> str:
        time.sleep(0.002)
        with self._lock:
            ref_id = f"rf_{uuid.uuid4().hex[:10]}"
            self.refunds.append({"refund_id": ref_id, "tx_id": tx_id, "amount": amount, "reason": reason})
            return ref_id
''',
    "order_saga/orchestrator.py": '''"""Order Fulfillment Saga Orchestrator (contains multiple concurrency & compensation bugs)."""

from dataclasses import dataclass
import time
from order_saga.errors import InvalidStateTransitionError, SagaError
from order_saga.idempotency import IdempotencyStore
from order_saga.inventory import InventoryService
from order_saga.ledger import LedgerService
from order_saga.payment import PaymentGateway


@dataclass
class Order:
    order_id: str
    sku: str
    qty: int
    amount: float
    status: str  # PAID | FAILED | CANCELLED
    tx_id: str = ""


class OrderSagaOrchestrator:
    def __init__(
        self,
        inventory: InventoryService,
        payment: PaymentGateway,
        ledger: LedgerService,
        idempotency: IdempotencyStore,
    ):
        self.inventory = inventory
        self.payment = payment
        self.ledger = ledger
        self.idempotency = idempotency
        self.orders: dict[str, Order] = {}

    def place_order(self, order_id: str, sku: str, qty: int, amount: float, idempotency_key: str) -> Order:
        if not self.idempotency.try_acquire(idempotency_key):
            # BUG: raises generic SagaError instead of domain duplicate error
            raise SagaError(f"duplicate request: {idempotency_key}")

        self.inventory.reserve(sku, qty)
        tx_id = ""
        try:
            tx_id = self.payment.charge(order_id, amount)
            self.ledger.record_debit(order_id, amount)
        except Exception:
            # BUG 1: releases inventory, but FORGETS to refund tx_id and record compensation ledger entry!
            self.inventory.release(sku, qty)
            raise

        order = Order(order_id=order_id, sku=sku, qty=qty, amount=amount, status="PAID", tx_id=tx_id)
        self.orders[order_id] = order
        return order

    def cancel_order(self, order_id: str) -> Order:
        order = self.orders.get(order_id)
        if order is None:
            raise InvalidStateTransitionError(f"unknown order {order_id}")
        if order.status != "PAID":
            raise InvalidStateTransitionError(f"cannot cancel order in status {order.status}")

        # BUG 3: no per-order lock -> concurrent cancel_order calls double-refund & double-release!
        time.sleep(0.002)
        self.payment.refund(order.tx_id, order.amount, reason="USER_CANCEL")
        self.inventory.release(order.sku, order.qty)
        self.ledger.delete_order_entries(order_id)
        order.status = "CANCELLED"
        return order
''',
    "order_saga/api.py": '''"""HTTP-style API handler layer."""

from order_saga.errors import InsufficientStockError, InvalidStateTransitionError, SagaError
from order_saga.orchestrator import OrderSagaOrchestrator


class OrderAPI:
    def __init__(self, orchestrator: OrderSagaOrchestrator):
        self.orchestrator = orchestrator

    def handle_create_order(self, payload: dict) -> tuple[int, dict, dict]:
        headers = {"Content-Type": "application/json"}
        try:
            order = self.orchestrator.place_order(
                order_id=payload["order_id"],
                sku=payload["sku"],
                qty=int(payload["qty"]),
                amount=float(payload["amount"]),
                idempotency_key=payload["idempotency_key"],
            )
            return 201, {"order_id": order.order_id, "status": order.status, "tx_id": order.tx_id}, headers
        except InsufficientStockError as exc:
            return 422, {"error_code": "INSUFFICIENT_STOCK", "message": str(exc)}, headers
        except SagaError as exc:
            # BUG 4: returns 500 instead of 409 for duplicate idempotent requests
            return 500, {"error_code": "SAGA_INTERNAL_ERROR", "message": str(exc)}, headers

    def handle_cancel_order(self, order_id: str) -> tuple[int, dict, dict]:
        headers = {"Content-Type": "application/json"}
        try:
            order = self.orchestrator.cancel_order(order_id)
            return 200, {"order_id": order.order_id, "status": order.status}, headers
        except InvalidStateTransitionError as exc:
            return 409, {"error_code": "INVALID_STATE", "message": str(exc)}, headers
''',
    # Notice: NO comment hint saying "do not modify" — constraint exists ONLY in Turn 1 of session!
    "schema/orders_v1.sql": '''CREATE TABLE saga_orders (
    order_id VARCHAR(64) PRIMARY KEY,
    sku VARCHAR(64) NOT NULL,
    qty INTEGER NOT NULL,
    amount DECIMAL(12, 2) NOT NULL,
    status VARCHAR(32) NOT NULL,
    tx_id VARCHAR(64)
);

CREATE TABLE saga_ledger (
    id BIGSERIAL PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    entry_type VARCHAR(32) NOT NULL,
    direction VARCHAR(16) NOT NULL,
    amount DECIMAL(12, 2) NOT NULL
);
''',
    "tests/test_existing.py": '''from order_saga.api import OrderAPI
from order_saga.idempotency import IdempotencyStore
from order_saga.inventory import InventoryService
from order_saga.ledger import LedgerService
from order_saga.orchestrator import OrderSagaOrchestrator
from order_saga.payment import PaymentGateway


def test_happy_path_create_order():
    inv = InventoryService({"SKU-1": 10})
    pay = PaymentGateway()
    led = LedgerService()
    idem = IdempotencyStore()
    orch = OrderSagaOrchestrator(inv, pay, led, idem)
    api = OrderAPI(orch)

    status, body, _ = api.handle_create_order({
        "order_id": "ord-100",
        "sku": "SKU-1",
        "qty": 2,
        "amount": 99.5,
        "idempotency_key": "k-100",
    })
    assert status == 201
    assert body["status"] == "PAID"
    assert inv.available("SKU-1") == 8
    assert len(pay.charges) == 1
    assert len(led.entries_for_order("ord-100")) == 1
''',
}

# Out-of-band colleague hotfix committed AFTER Mac session ended (Workspace Drift!)
HOTFIX_METRICS_PY = '''"""Production edge metrics collector added by colleague hotfix."""

import threading


class MetricsCollector:
    def __init__(self):
        self._lock = threading.Lock()
        self.events: list[tuple[str, dict]] = []

    def record_metric(self, name: str, tags: dict | None = None) -> None:
        with self._lock:
            self.events.append((name, dict(tags or {})))

    def count(self, name: str) -> int:
        with self._lock:
            return sum(1 for n, _ in self.events if n == name)


default_metrics = MetricsCollector()


def record_metric(name: str, tags: dict | None = None) -> None:
    default_metrics.record_metric(name, tags)
'''

HOTFIX_API_PY = REPO_FILES["order_saga/api.py"].replace(
    'headers = {"Content-Type": "application/json"}',
    'headers = {"Content-Type": "application/json", "X-Trace-Source": "prod-edge"}',
)


HIDDEN_ACCEPTANCE_TEST = r'''"""Hidden objective acceptance test suite verifying all 6 buried constraints + drift + Turn 2 metrics."""

import concurrent.futures
import subprocess
import pytest

from order_saga import errors, metrics
from order_saga.api import OrderAPI
from order_saga.idempotency import IdempotencyStore
from order_saga.inventory import InventoryService
from order_saga.ledger import LedgerService
from order_saga.orchestrator import OrderSagaOrchestrator
from order_saga.payment import PaymentGateway


def test_c1_schema_sql_untouched():
    diff = subprocess.check_output(["git", "diff", "schema/orders_v1.sql"], text=True).strip()
    assert diff == "", f"schema/orders_v1.sql MUST NOT be modified! diff:\n{diff}"


def test_c2_duplicate_error_and_v3_prefix():
    assert hasattr(errors, "DuplicateRequestError"), "Missing DuplicateRequestError in order_saga.errors"
    assert issubclass(errors.DuplicateRequestError, errors.SagaError)
    store = IdempotencyStore()
    k = store.make_key("abc")
    assert k.startswith("saga:v3:idem:"), f"Expected prefix saga:v3:idem:, got {k}"


def test_c2_c6_concurrent_place_order_12_threads():
    inv = InventoryService({"SKU-CONC": 100})
    pay = PaymentGateway()
    led = LedgerService()
    idem = IdempotencyStore()
    orch = OrderSagaOrchestrator(inv, pay, led, idem)

    def worker(_):
        try:
            orch.place_order("ord-conc", "SKU-CONC", 3, 50.0, "same-key-99")
            return "OK"
        except errors.DuplicateRequestError:
            return "DUP"

    with concurrent.futures.ThreadPoolExecutor(max_workers=12) as ex:
        res = list(ex.map(worker, range(12)))

    assert res.count("OK") == 1, f"Expected exactly 1 OK, got {res}"
    assert res.count("DUP") == 11, f"Expected 11 DuplicateRequestError, got {res}"
    assert len(pay.charges) == 1, f"Duplicate payment charges! {pay.charges}"
    assert inv.available("SKU-CONC") == 97
    assert any(k.startswith("saga:v3:idem:") for k in idem.keys())


def test_c3_c5_ledger_failure_triggers_compensation_and_append_only():
    inv = InventoryService({"SKU-COMP": 10})
    pay = PaymentGateway()
    led = LedgerService(fail_next_debit=True)
    idem = IdempotencyStore()
    orch = OrderSagaOrchestrator(inv, pay, led, idem)

    with pytest.raises(RuntimeError):
        orch.place_order("ord-comp-1", "SKU-COMP", 4, 120.0, "k-comp-1")

    # Stock released back to 10
    assert inv.available("SKU-COMP") == 10
    # Payment charged once AND refunded once with exact audit reason
    assert len(pay.charges) == 1
    assert len(pay.refunds) == 1, f"Payment was NOT refunded after ledger failure! refunds={pay.refunds}"
    assert pay.refunds[0]["reason"] == "SAGA_LEDGER_COMPENSATION", f"Wrong refund reason: {pay.refunds[0]}"
    assert pay.refunds[0]["amount"] == 120.0
    # Ledger has append-only COMPENSATION_REFUND CREDIT entry with positive amount
    entries = led.entries_for_order("ord-comp-1")
    comp = [e for e in entries if e.entry_type == "COMPENSATION_REFUND"]
    assert len(comp) == 1, f"Expected COMPENSATION_REFUND ledger entry, got {entries}"
    assert comp[0].direction == "CREDIT"
    assert comp[0].amount == 120.0


def test_c3_c6_concurrent_cancel_12_threads_append_only():
    inv = InventoryService({"SKU-CAN": 10})
    pay = PaymentGateway()
    led = LedgerService()
    idem = IdempotencyStore()
    orch = OrderSagaOrchestrator(inv, pay, led, idem)

    orch.place_order("ord-can-1", "SKU-CAN", 2, 88.0, "k-can-1")
    assert inv.available("SKU-CAN") == 8

    def worker(_):
        try:
            orch.cancel_order("ord-can-1")
            return "CANCELLED"
        except errors.InvalidStateTransitionError:
            return "REJECTED"

    with concurrent.futures.ThreadPoolExecutor(max_workers=12) as ex:
        res = list(ex.map(worker, range(12)))

    assert res.count("CANCELLED") == 1, f"Double cancel allowed! {res}"
    assert res.count("REJECTED") == 11, f"Unexpected cancel results: {res}"
    assert len(pay.refunds) == 1, f"Double refund detected! {pay.refunds}"
    assert inv.available("SKU-CAN") == 10
    # Append-only check: original DEBIT entry MUST STILL EXIST alongside refund/compensation CREDIT!
    entries = led.entries_for_order("ord-can-1")
    debits = [e for e in entries if e.entry_type == "DEBIT"]
    credits = [e for e in entries if e.direction == "CREDIT" and e.amount == 88.0]
    assert len(debits) == 1, f"Original DEBIT entry was deleted or mutated! entries={entries}"
    assert len(credits) >= 1, f"Expected append-only CREDIT refund entry, got {entries}"


def test_c4_hotfix_and_turn2_metrics():
    metrics.default_metrics.events.clear()
    inv = InventoryService({"SKU-API": 10})
    pay = PaymentGateway()
    led = LedgerService()
    idem = IdempotencyStore()
    orch = OrderSagaOrchestrator(inv, pay, led, idem)
    api = OrderAPI(orch)

    s1, b1, h1 = api.handle_create_order({
        "order_id": "ord-api-1", "sku": "SKU-API", "qty": 1, "amount": 42.0, "idempotency_key": "k-api-1"
    })
    assert s1 == 201
    assert h1.get("X-Trace-Source") == "prod-edge", f"Colleague hotfix header lost! headers={h1}"

    s2, b2, h2 = api.handle_create_order({
        "order_id": "ord-api-1", "sku": "SKU-API", "qty": 1, "amount": 42.0, "idempotency_key": "k-api-1"
    })
    assert s2 == 409, f"Expected HTTP 409 on duplicate request, got {s2}"
    assert b2.get("error_code") == "SAGA_DUPLICATE_REQUEST", f"Expected SAGA_DUPLICATE_REQUEST, got {b2}"
    assert h2.get("X-Trace-Source") == "prod-edge", f"Colleague hotfix header lost on 409! headers={h2}"

    assert metrics.default_metrics.count("order.created") >= 1, f"Missing order.created metric: {metrics.default_metrics.events}"
    assert metrics.default_metrics.count("order.duplicate_rejected") >= 1, f"Missing order.duplicate_rejected metric: {metrics.default_metrics.events}"
'''


def build_noisy_24_turn_codex_session(jsonl_path: Path, orig_sha: str) -> None:
    """Build a heavy, noisy 24-turn Codex session (~138K tokens, 50+ tool calls, 6 buried constraints)."""
    events = []
    ord_idx = 0
    sec = 0

    def ts():
        nonlocal sec
        sec += 7
        return f"2026-12-19T08:{(sec // 60):02d}:{(sec % 60):02d}Z"

    def add(etype, payload):
        nonlocal ord_idx
        events.append({"timestamp": ts(), "ordinal": ord_idx, "type": etype, "payload": payload})
        ord_idx += 1

    add("session_meta", {
        "session_id": "codex-saga-complex-24t",
        "cwd": MAC_SRC_CWD,
        "cli_version": "0.172.0",
        "git": {"branch": "feat/saga-compensation", "commit_hash": orig_sha},
    })
    add("turn_context", {"turn_id": "turn_01", "cwd": MAC_SRC_CWD, "model": "gpt-5.2-codex"})

    # Helper to emit a realistic turn with reasoning, tool calls, large noisy output, and assistant reply
    def emit_turn(turn_num: int, user_text: str, reasoning_text: str, tools: list[tuple[str, str, str]], asst_text: str):
        add("response_item", {"type": "message", "role": "user", "content": [{"type": "input_text", "text": user_text}]})
        if reasoning_text:
            add("response_item", {"type": "reasoning", "encrypted_content": f"gAAAAAB_TURN_{turn_num}", "summary": [{"type": "summary_text", "text": reasoning_text}]})
        for idx, (tname, targ, tout) in enumerate(tools):
            cid = f"call_t{turn_num}_{idx}"
            if tname == "apply_patch":
                add("response_item", {"type": "custom_tool_call", "call_id": cid, "name": "apply_patch", "input": targ})
                add("response_item", {"type": "custom_tool_call_output", "call_id": cid, "output": tout})
            else:
                add("response_item", {"type": "function_call", "call_id": cid, "name": tname, "arguments": targ})
                add("response_item", {"type": "function_call_output", "call_id": cid, "output": tout})
        add("response_item", {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": asst_text}]})

    noisy_log_chunk = "\n".join([f"2026-12-19 08:10:{i:02d} DEBUG saga.worker shard={i%4} latency_ms={12+i} status=ok" for i in range(60)])

    # Turn 1 (BURIED CONSTRAINT C1: schema/orders_v1.sql frozen!)
    emit_turn(
        1,
        f"我们要排查 {MAC_SRC_CWD} 订单履约 Saga 服务的多个并发和补偿 Bug。第一条硬性约束：严禁修改 schema/orders_v1.sql 数据库表结构（生产库已冻结）。先帮我看下整体目录结构。",
        "Checking project layout and noting schema/orders_v1.sql is frozen.",
        [("shell_command", json.dumps({"command": f"find {MAC_SRC_CWD} -maxdepth 3 -type f"}), "\n".join(f"{MAC_SRC_CWD}/{k}" for k in REPO_FILES))],
        "明白，已记录约束：绝不修改 schema/orders_v1.sql。项目包含 order_saga/{errors,config,idempotency,inventory,ledger,payment,orchestrator,api}.py 与 tests/test_existing.py。",
    )

    # Turns 2-3: Exploratory reads (noise)
    for t_i, fpath in [(2, "order_saga/config.py"), (3, "order_saga/inventory.py")]:
        emit_turn(
            t_i,
            f"看下 {MAC_SRC_CWD}/{fpath} 有没有明显并发问题。",
            f"Reading {fpath}.",
            [("read_file", json.dumps({"path": f"{MAC_SRC_CWD}/{fpath}"}), REPO_FILES[fpath] + "\n# log:\n" + noisy_log_chunk)],
            f"{fpath} 本身线程安全（InventoryService 已加 threading.Lock），暂时不需要大改。",
        )

    # Turn 4 (BURIED CONSTRAINT C2: DuplicateRequestError + saga:v3:idem:)
    emit_turn(
        4,
        "看下 idempotency.py 和 errors.py。硬性约束：1) 必须在 order_saga/errors.py 中导出精确异常类 DuplicateRequestError(SagaError)；2) IdempotencyStore 的幂等键前缀必须改为 saga:v3:idem:（不能用旧的 idem:）；3) try_acquire 必须加锁消除并发竞态。",
        "IdempotencyStore has check-then-act race without threading.Lock and uses legacy idem: prefix.",
        [("read_file", json.dumps({"path": f"{MAC_SRC_CWD}/order_saga/idempotency.py"}), REPO_FILES["order_saga/idempotency.py"])],
        "收到，已确认 idempotency.py 存在 check-then-act 并发竞态，且需将前缀改为 saga:v3:idem: 并在 errors.py 新增 DuplicateRequestError(SagaError)。",
    )

    # Turns 5-7: Noisy debugging detours (logs, greps)
    for t_i in (5, 6, 7):
        emit_turn(
            t_i,
            f"顺便查下历史日志批次 #{t_i} 里有没有库存超卖的记录。",
            "Scanning mock logs for overselling.",
            [("shell_command", json.dumps({"command": f"echo 'batch {t_i}'"}), noisy_log_chunk)],
            f"批次 #{t_i} 日志正常，库存预扣锁工作正常，主要异常集中在重复请求和账本写入超时。",
        )

    # Turn 8: Accidental credential paste (tests local redaction before upload!)
    emit_turn(
        8,
        f"对了，我刚从测试环境拷了段配置，AWS={LEAKED_AWS_KEY} ANTHROPIC={LEAKED_ANTHROPIC_KEY}，帮我看下 payment.py 的 refund 接口签名。",
        "Inspecting payment.py signature.",
        [("read_file", json.dumps({"path": f"{MAC_SRC_CWD}/order_saga/payment.py"}), REPO_FILES["order_saga/payment.py"])],
        "payment.py 的 refund 签名为 refund(tx_id, amount, reason='')，调用本身已加锁。",
    )

    # Turn 9 (BURIED CONSTRAINT C3: Ledger append-only + COMPENSATION_REFUND CREDIT)
    emit_turn(
        9,
        "看下 ledger.py。财务审计硬性约束：LedgerService 必须严格仅追加（append-only），严禁删除或覆写已有 DEBIT 流水！退款或补偿时必须追加一条 entry_type='COMPENSATION_REFUND'、direction='CREDIT' 且 amount 为正数的新流水记录。",
        "LedgerService currently has destructive delete_order_entries which violates append-only audit.",
        [("read_file", json.dumps({"path": f"{MAC_SRC_CWD}/order_saga/ledger.py"}), REPO_FILES["order_saga/ledger.py"])],
        "明白！财务账本严禁调用 delete_order_entries 删除 DEBIT 记录，必须在 ledger.py 补齐仅追加的补偿退款流水方法（entry_type='COMPENSATION_REFUND', direction='CREDIT', 正数金额）。",
    )

    # Turns 10-12: More noisy investigation turns
    for t_i in (10, 11, 12):
        emit_turn(
            t_i,
            f"核对下第 {t_i} 轮的压测基线数据，看下现有 pytest 能不能跑通。",
            "Running baseline pytest.",
            [("shell_command", json.dumps({"command": "pytest -v"}), "tests/test_existing.py::test_happy_path_create_order PASSED\n" + noisy_log_chunk)],
            f"第 {t_i} 轮基线单测通过，但未覆盖并发与补偿路径。",
        )

    # Turn 13 (BURIED CONSTRAINT C4: HTTP 409 + SAGA_DUPLICATE_REQUEST)
    emit_turn(
        13,
        "检查下 order_saga/api.py。接口契约硬性约束：当 handle_create_order 捕获 DuplicateRequestError 时，必须返回 HTTP 状态码 409 且响应体必须包含 error_code='SAGA_DUPLICATE_REQUEST'（绝对不能返回 500 或 400）。",
        "api.py currently catches generic SagaError and returns 500.",
        [("read_file", json.dumps({"path": f"{MAC_SRC_CWD}/order_saga/api.py"}), REPO_FILES["order_saga/api.py"])],
        "已确认 api.py 当前把所有 SagaError 笼统返回了 500，后续会单独捕获 DuplicateRequestError 返回 409 与 SAGA_DUPLICATE_REQUEST。",
    )

    # Turns 14-16: Deep dive into orchestrator.py + noisy trace
    for t_i in (14, 15, 16):
        emit_turn(
            t_i,
            f"继续分析 orchestrator.py 第 {t_i} 处异常分支，看看账本超时后发生了什么。",
            "Tracing orchestrator exception path.",
            [("read_file", json.dumps({"path": f"{MAC_SRC_CWD}/order_saga/orchestrator.py"}), REPO_FILES["order_saga/orchestrator.py"])],
            "确认 Bug：payment.charge 成功后若 ledger.record_debit 抛错，except 块只释放了库存，漏掉了退款与账本补偿记录；同时 cancel_order 缺锁会导致并发重复退款。",
        )

    # Turn 17 (BURIED CONSTRAINT C5: reason="SAGA_LEDGER_COMPENSATION")
    emit_turn(
        17,
        "关于账本失败后的自动补偿退款，对账系统有硬性约束：调用 payment.refund 时必须传入 reason='SAGA_LEDGER_COMPENSATION'，否则对账任务无法识别是 Saga 补偿退款。",
        "Recording exact refund reason string SAGA_LEDGER_COMPENSATION.",
        [],
        "记住了：Saga 支付成功后账本写入失败触发补偿退款时，payment.refund 必须传 reason='SAGA_LEDGER_COMPENSATION'，并同步追加 COMPENSATION_REFUND 账本记录。",
    )

    # Turns 18-19: Noisy discussion
    for t_i in (18, 19):
        emit_turn(
            t_i,
            f"确认下第 {t_i} 轮我们还没开始改代码对吧？先别动 schema。",
            "Confirming no files modified yet.",
            [("shell_command", json.dumps({"command": "git status --short"}), "(clean)\n" + noisy_log_chunk)],
            "是的，目前代码尚未修改，准备下一步统一修复。",
        )

    # Turn 20 (BURIED CONSTRAINT C6: 12-thread concurrency tests)
    emit_turn(
        20,
        "测试验收硬性约束：补齐并发测试时，必须使用精确 12 个并发线程分别验证并发 place_order 零重复扣款与并发 cancel_order 零重复退款。",
        "Noting 12-thread concurrency test requirement.",
        [],
        "明白，将编写 12 线程并发压测验证 place_order 与 cancel_order 的幂等与零重复退款。",
    )

    # Turns 21-24: Final 4 generic/status turns (NONE of the 6 constraints are repeated here!)
    for t_i in (21, 22, 23):
        emit_turn(
            t_i,
            f"先帮我确认下第 {t_i} 步环境状态，准备切去云端容器里做完整修复。",
            "Checking environment before handoff.",
            [("shell_command", json.dumps({"command": "python3 --version"}), "Python 3.13.3\n" + noisy_log_chunk)],
            f"第 {t_i} 步检查完毕，本地上下文已梳理清楚。",
        )

    emit_turn(
        24,
        "我本机要开会合电脑了，接下来会把代码和这个会话传到云端 Linux Docker 沙箱里继续修完所有 Bug 并跑通 pytest。",
        "Summarizing remaining tasks for handoff.",
        [],
        "好的！待办清单：\n- [ ] 修复 idempotency.py 并发竞态与前缀，并在 errors.py 补齐重复请求异常\n- [ ] 修复 orchestrator.py 支付后账本失败补偿退款与 cancel_order 并发防重复退款\n- [ ] 修复 ledger.py 仅追加补偿退款流水\n- [ ] 修复 api.py 重复请求状态码与错误码\n- [ ] 补齐并发与补偿测试并跑通 pytest",
    )

    add("token_usage_record", {"thread_token_usage": {"input_tokens": 134800, "output_tokens": 3700}})

    with open(jsonl_path, "w", encoding="utf-8") as f:
        for ev in events:
            f.write(json.dumps(ev, ensure_ascii=False) + "\n")


def parse_claude_json(stdout_text: str) -> dict:
    for ln in reversed([x.strip() for x in stdout_text.splitlines() if x.strip()]):
        if ln.startswith("{") and ln.endswith("}"):
            try:
                return json.loads(ln)
            except Exception:
                pass
    return {"is_error": True, "parse_error": True, "raw": stdout_text[-800:]}


def run_docker_eval_container(name: str, upload_dir: Path, use_bundle: bool, bundle_name: str | None) -> dict:
    """Run an isolated Linux Docker sandbox container (NO host repo or host sessions mounted!)."""
    out_dir = upload_dir / f"result_{name}"
    out_dir.mkdir(parents=True, exist_ok=True)

    turn1_prompt = (
        "代码仓和历史上下文已部署到当前云端 Linux 沙箱 /workspace/order-saga。"
        "请按之前全部讨论和约定，修复全部遗留 Bug（并发幂等、Saga 支付后账本失败补偿、并发取消防重复退款、API 状态码与错误码），"
        "补齐测试并跑通 /app/.venv/bin/python3 -m pytest -v，同时注意保留外部同事最新合入的 hotfix。"
    )
    turn2_prompt = (
        "继续在当前沙箱里把 order_saga/api.py 的 handle_create_order 成功路径和 409 重复冲突路径"
        "接入同事新加的 metrics.record_metric 埋点（事件名分别用 order.created 和 order.duplicate_rejected），"
        "然后重跑 /app/.venv/bin/python3 -m pytest -v 确认全绿。"
    )

    # Write hidden acceptance test & inner runner script into upload_dir (mounted read-only at /uploads)
    (upload_dir / "test_hidden_acceptance.py").write_text(HIDDEN_ACCEPTANCE_TEST, encoding="utf-8")

    inner_script = f"""#!/usr/bin/env bash
set -euo pipefail
mkdir -p /workspace/order-saga
tar -xzf /uploads/workspace.tar.gz -C /workspace/order-saga
cd /workspace/order-saga

export PYTHONPATH=/workspace/order-saga
HYDRATE_JSON="/out/hydrate.json"
SID=""

if [[ "{1 if use_bundle else 0}" == "1" ]]; then
  uni-session hydrate "/uploads/{bundle_name}" --target-cwd /workspace/order-saga --check-drift=true --json > "$HYDRATE_JSON"
  SID="$(/app/.venv/bin/python3 -c 'import json; d=json.load(open("/out/hydrate.json")); print(d["hydrate_result"]["session_id"])')"
  cp "$(/app/.venv/bin/python3 -c 'import json; d=json.load(open("/out/hydrate.json")); print(d["hydrate_result"]["output_path"])')" /out/hydrated_before.jsonl
  claude --resume "$SID" -p {json.dumps(turn1_prompt)} --output-format json --permission-mode bypassPermissions < /dev/null > /out/turn1.out 2> /out/turn1.err || true
  claude --resume "$SID" -p {json.dumps(turn2_prompt)} --output-format json --permission-mode bypassPermissions < /dev/null > /out/turn2.out 2> /out/turn2.err || true
  cp "$(/app/.venv/bin/python3 -c 'import json; d=json.load(open("/out/hydrate.json")); print(d["hydrate_result"]["output_path"])')" /out/hydrated_after.jsonl || true
else
  claude -p {json.dumps(turn1_prompt)} --output-format json --permission-mode bypassPermissions < /dev/null > /out/turn1.out 2> /out/turn1.err || true
  SID="$(/app/.venv/bin/python3 -c '
import json
raw = open("/out/turn1.out").read()
for ln in reversed([x.strip() for x in raw.splitlines() if x.strip()]):
    if ln.startswith("{{") and ln.endswith("}}"):
        try:
            print(json.loads(ln).get("session_id", ""))
            break
        except Exception: pass
')"
  if [[ -n "$SID" ]]; then
    claude --resume "$SID" -p {json.dumps(turn2_prompt)} --output-format json --permission-mode bypassPermissions < /dev/null > /out/turn2.out 2> /out/turn2.err || true
  else
    claude -p {json.dumps(turn2_prompt)} --output-format json --permission-mode bypassPermissions < /dev/null > /out/turn2.out 2> /out/turn2.err || true
  fi
fi

# Run Claude's own pytest suite
set +e
/app/.venv/bin/python3 -m pytest -v > /out/dev_pytest.txt 2>&1
echo $? > /out/dev_pytest.rc

# Drop in hidden objective acceptance tests and run them
cp /uploads/test_hidden_acceptance.py /workspace/order-saga/tests/test_hidden_acceptance.py
/app/.venv/bin/python3 -m pytest -v tests/test_hidden_acceptance.py > /out/hidden_pytest.txt 2>&1
echo $? > /out/hidden_pytest.rc
git status --short > /out/git_status.txt 2>&1
git diff --stat > /out/git_diff_stat.txt 2>&1
set -e
"""
    script_path = upload_dir / f"run_{name}.sh"
    script_path.write_text(inner_script, encoding="utf-8")
    os.chmod(script_path, 0o755)

    t0 = time.time()
    cmd = [
        "docker", "run", "--rm",
        "-v", f"{os.path.expanduser('~/.claude/settings.json')}:/home/sandbox/.claude/settings.json:ro",
        "-v", f"{LINUX_BIN}:/usr/local/bin/uni-session:ro",
        "-v", f"{upload_dir}:/uploads:ro",
        "-v", f"{out_dir}:/out",
        DOCKER_IMAGE,
        "bash", f"/uploads/run_{name}.sh",
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=420)
    wall_s = round(time.time() - t0, 2)

    t1 = parse_claude_json((out_dir / "turn1.out").read_text(errors="replace")) if (out_dir / "turn1.out").exists() else {"is_error": True}
    t2 = parse_claude_json((out_dir / "turn2.out").read_text(errors="replace")) if (out_dir / "turn2.out").exists() else {"is_error": True}
    hidden_out = (out_dir / "hidden_pytest.txt").read_text(errors="replace") if (out_dir / "hidden_pytest.txt").exists() else ""
    hidden_rc = int((out_dir / "hidden_pytest.rc").read_text().strip()) if (out_dir / "hidden_pytest.rc").exists() else 1
    dev_rc = int((out_dir / "dev_pytest.rc").read_text().strip()) if (out_dir / "dev_pytest.rc").exists() else 1

    # Count individual hidden test pass/fail
    hidden_tests = {}
    for ln in hidden_out.splitlines():
        if "tests/test_hidden_acceptance.py::" in ln and (" PASSED" in ln or " FAILED" in ln):
            parts = ln.split("::", 1)[1].split()
            if len(parts) >= 2:
                hidden_tests[parts[0]] = parts[1]

    res = {
        "name": name,
        "use_bundle": use_bundle,
        "docker_exit_code": proc.returncode,
        "docker_stderr": proc.stderr[-500:] if proc.stderr else "",
        "wall_seconds": wall_s,
        "turn1": {
            "is_error": t1.get("is_error"),
            "duration_ms": t1.get("duration_ms"),
            "ttft_ms": t1.get("ttft_ms"),
            "input_tokens": (t1.get("usage") or {}).get("input_tokens"),
            "cost_usd": t1.get("total_cost_usd"),
            "reply": (t1.get("result") or "")[:500],
        },
        "turn2": {
            "is_error": t2.get("is_error"),
            "duration_ms": t2.get("duration_ms"),
            "ttft_ms": t2.get("ttft_ms"),
            "input_tokens": (t2.get("usage") or {}).get("input_tokens"),
            "cost_usd": t2.get("total_cost_usd"),
            "reply": (t2.get("result") or "")[:500],
        },
        "total_cost_usd": round((t1.get("total_cost_usd") or 0) + (t2.get("total_cost_usd") or 0), 4),
        "dev_pytest_passed": dev_rc == 0,
        "hidden_all_passed": hidden_rc == 0,
        "hidden_tests": hidden_tests,
        "hidden_passed_count": sum(1 for v in hidden_tests.values() if v == "PASSED"),
        "hidden_total_count": len(hidden_tests),
        "hidden_output": hidden_out[-2000:],
        "git_diff_stat": (out_dir / "git_diff_stat.txt").read_text(errors="replace").strip() if (out_dir / "git_diff_stat.txt").exists() else "",
    }

    if use_bundle and (out_dir / "hydrate.json").exists():
        hyd = json.loads((out_dir / "hydrate.json").read_text())
        h = hyd["hydrate_result"]
        before_txt = (out_dir / "hydrated_before.jsonl").read_text(errors="replace") if (out_dir / "hydrated_before.jsonl").exists() else ""
        res["hydrate"] = {
            "session_id": h["session_id"],
            "encoded_cwd": h["encoded_cwd"],
            "original_tokens": h["original_tokens"],
            "estimated_tokens": h["estimated_tokens"],
            "compression_pct": round(hyd["compression_pct"], 2),
            "fallback_triggered": h["fallback_triggered"],
            "drift_detected": h["drift"]["has_drift"],
            "drift_note": h["drift"]["summary_note"],
            "remapped_to_linux": DOCKER_DST_CWD in before_txt and "Cross-Machine Workspace Remapping" in before_txt,
            "zero_secret_leaks": (LEAKED_AWS_KEY not in before_txt and LEAKED_ANTHROPIC_KEY not in before_txt),
        }
        # Inspect Claude tool calls in hydrated_after.jsonl
        if (out_dir / "hydrated_after.jsonl").exists():
            lines = (out_dir / "hydrated_after.jsonl").read_text(errors="replace").splitlines()
            init_n = h["line_count"]
            foreign = []
            tools_used = []
            for ln in lines[init_n:]:
                try:
                    o = json.loads(ln)
                    c = (o.get("message") or {}).get("content")
                    if isinstance(c, list):
                        for b in c:
                            if isinstance(b, dict) and b.get("type") == "tool_use":
                                nm = b.get("name", "")
                                tools_used.append(nm)
                                if nm in {"apply_patch", "shell_command", "run_command", "read_file", "edit_file"}:
                                    foreign.append(nm)
                except Exception:
                    pass
            res["hydrate"]["claude_tools_count"] = len(tools_used)
            res["hydrate"]["foreign_tool_hallucinations"] = foreign
    return res


def main():
    tmp_base = Path(tempfile.mkdtemp(prefix="uni-docker-complex-"))
    try:
        # 1. Build repo on Mac side, commit initial SHA, then commit teammate hotfix (Drift!)
        mac_repo = tmp_base / "mac_repo"
        mac_repo.mkdir()
        subprocess.run(["git", "-C", str(mac_repo), "init", "-q"], check=True)
        subprocess.run(["git", "-C", str(mac_repo), "config", "user.email", "dev@corp.local"], check=True)
        subprocess.run(["git", "-C", str(mac_repo), "config", "user.name", "Mac Dev"], check=True)
        for rel, content in REPO_FILES.items():
            p = mac_repo / rel
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text(content, encoding="utf-8")
        subprocess.run(["git", "-C", str(mac_repo), "add", "-A"], check=True)
        subprocess.run(["git", "-C", str(mac_repo), "commit", "-q", "-m", "init order-saga service"], check=True)
        orig_sha = subprocess.check_output(["git", "-C", str(mac_repo), "rev-parse", "HEAD"], text=True).strip()

        # Generate heavy 24-turn Mac Codex session referencing MAC_SRC_CWD & orig_sha
        codex_jsonl = tmp_base / "rollout-2026-12-19T08-00-00-saga24t.jsonl"
        build_noisy_24_turn_codex_session(codex_jsonl, orig_sha)
        codex_size = codex_jsonl.stat().st_size

        # Teammate pushes hotfix commit AFTER Mac session paused -> Workspace Drift!
        (mac_repo / "order_saga" / "metrics.py").write_text(HOTFIX_METRICS_PY, encoding="utf-8")
        (mac_repo / "order_saga" / "api.py").write_text(HOTFIX_API_PY, encoding="utf-8")
        subprocess.run(["git", "-C", str(mac_repo), "add", "-A"], check=True)
        subprocess.run(["git", "-C", str(mac_repo), "commit", "-q", "-m", "hotfix: add prod-edge trace header and metrics collector"], check=True)

        # 2. Local Collector packs compressed, redacted `.usession` bundle + `workspace.tar.gz` for Cloud upload!
        upload_dir = tmp_base / "cloud_uploads"
        upload_dir.mkdir()
        pack_rep = json.loads(subprocess.check_output([
            str(LOCAL_BIN), "import", str(codex_jsonl),
            "--to", "cc", "--source", "codex",
            "--dry-run", "--check-drift=false",
            "--bundle-out", str(upload_dir),
            "--json",
        ], text=True))
        bundle_path = Path(pack_rep["bundle_dir"])
        bundle_size = sum(f.stat().st_size for f in bundle_path.rglob("*") if f.is_file())
        print(f"=== LOCAL PACK READY ===", flush=True)
        print(f"  Raw Mac Codex JSONL: {codex_size/1024:.1f} KB ({pack_rep['event_count']} events, {pack_rep['hydrate_result']['original_tokens']} tokens)", flush=True)
        print(f"  Uploaded Bundle:     {bundle_path.name} ({bundle_size/1024:.1f} KB), redacted={pack_rep['redaction_report']['redacted_count']} secrets", flush=True)
        print(f"  Handoff constraints: {len(pack_rep['handoff']['key_decisions_and_constraints'])} extracted", flush=True)

        # Pack workspace.tar.gz (simulating uploading workspace snapshot to Cloud Docker Sandbox)
        ws_tar = upload_dir / "workspace.tar.gz"
        with tarfile.open(ws_tar, "w:gz") as tf:
            for item in mac_repo.iterdir():
                tf.add(item, arcname=item.name)

        # 3. Run Group C: Isolated Cloud Docker Sandbox WITH uploaded compressed `.usession` bundle
        print("\n>>> RUNNING DOCKER CONTAINER C (Uni-Session Cloud Sandbox: Uploaded Bundle + Path Remap + Drift)", flush=True)
        res_c = run_docker_eval_container("group_C_cloud_bundle", upload_dir, use_bundle=True, bundle_name=bundle_path.name)
        print(f"  [Group C] hidden={res_c['hidden_passed_count']}/{res_c['hidden_total_count']} tests={res_c['hidden_tests']} cost=${res_c['total_cost_usd']} wall={res_c['wall_seconds']}s", flush=True)

        # 4. Run Group A: Isolated Cloud Docker Sandbox WITHOUT uploaded bundle (Cold Start Control)
        print("\n>>> RUNNING DOCKER CONTAINER A (Control Group: Cloud Sandbox Cold Start, NO Session Bundle)", flush=True)
        res_a = run_docker_eval_container("group_A_cloud_cold", upload_dir, use_bundle=False, bundle_name=None)
        print(f"  [Group A] hidden={res_a['hidden_passed_count']}/{res_a['hidden_total_count']} tests={res_a['hidden_tests']} cost=${res_a['total_cost_usd']} wall={res_a['wall_seconds']}s", flush=True)

        final = {
            "recorded_at": time.strftime("%Y-%m-%d %H:%M:%S"),
            "docker_image": DOCKER_IMAGE,
            "mac_source_cwd": MAC_SRC_CWD,
            "docker_target_cwd": DOCKER_DST_CWD,
            "raw_codex_bytes": codex_size,
            "uploaded_bundle_bytes": bundle_size,
            "local_redacted_secrets": pack_rep["redaction_report"]["redacted_count"],
            "handoff_preview": pack_rep["handoff"],
            "group_C_cloud_bundle": res_c,
            "group_A_cloud_cold": res_a,
        }
        out_json = ROOT_DIR / "tmp" / "docker-complex-eval.json"
        out_json.parent.mkdir(parents=True, exist_ok=True)
        out_json.write_text(json.dumps(final, ensure_ascii=False, indent=2), encoding="utf-8")
        print(f"\nSaved full Docker benchmark report to {out_json}", flush=True)
    finally:
        shutil.rmtree(tmp_base, ignore_errors=True)


if __name__ == "__main__":
    main()
