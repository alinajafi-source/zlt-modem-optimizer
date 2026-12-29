#!/usr/bin/env python3
"""
ZLT / Tozed 5G/4G Router Signal Optimizer
-----------------------------------------
Directly communicates with the router's local web API (/cgi-bin/http.cgi)
to test Network Mode, 4G Band Lock, and 4G Physical Cell Lock permutations,
ranks them for stability and reliability, applies the best configuration,
and lets you step through the next-best options interactively.

Zero external dependencies (Python 3.8+ standard library only).
Tested on firmware 1.5.13 (ZLT X28 / Tozed 5G/4G Wireless Router platform).
"""

from __future__ import annotations

import getpass
import hashlib
import itertools
import json
import os
import secrets
import sys
import time
import urllib.error
import urllib.request
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple


# --- Router CGI Command IDs (from router firmware main.js) ---
CMD_LOCK_PHY_CELL = 160
CMD_LOCK_BAND = 161
CMD_SYS_INFO_NETWORK = 205
CMD_GET_NEXT_LOGIN_TIME = 232
CMD_LOGIN = 100
CMD_LOGOUT = 101
CMD_NETWORKSET_MODE_MT2731 = 256
CMD_GET_NEIGHBOR_INFO = 282
CMD_RESCAN_NETWORK = 288

# Network Mode hex values (from networkSet.js)
MODE_NAMES = {
    "1": "2G Only",
    "2": "3G Only",
    "3": "3G/2G",
    "4": "4G Only",
    "6": "4G/3G",
    "7": "4G/3G/2G",
    "C": "5G NSA Only",
    "10": "5G SA Only",
    "1C": "5G (SA+NSA)/4G (Auto)",
    "20": "4G FDD Only",
    "40": "4G TDD Only",
    "E": "5G NSA/4G/3G",
    "F": "5G NSA/4G/3G/2G",
    "1E": "5G SA+NSA/4G/3G",
    "1F": "5G SA+NSA/4G/3G/2G",
}

BACKUP_FILE = "backup_baseline.json"


# --- Helpers ---
def bands_to_hex(bands: List[int]) -> str:
    """Convert 1-based band numbers (e.g. [1, 3, 7]) to lowercase hex bitmask."""
    mask = 0
    for b in bands:
        if 1 <= b <= 128:
            mask |= 1 << (b - 1)
    return format(mask, "x") if mask else ""


def hex_to_bands(hex_str: str) -> List[int]:
    """Convert router hex band bitmask to sorted list of 1-based band numbers."""
    if not hex_str:
        return []
    try:
        mask = int(hex_str.strip(), 16)
    except ValueError:
        return []
    bands = []
    bit = 0
    while mask:
        if mask & 1:
            bands.append(bit + 1)
        mask >>= 1
        bit += 1
    return bands


def safe_float(val: Any) -> Optional[float]:
    if val is None:
        return None
    s = str(val).strip().split("/")[0].strip()
    if not s or s == "-":
        return None
    try:
        return float(s)
    except ValueError:
        return None


def parse_bandwidth_total(bw_str: str) -> float:
    """Parse strings like '20+20+20' into total MHz (60.0)."""
    if not bw_str:
        return 0.0
    first = str(bw_str).split("/")[0].strip()
    total = 0.0
    for part in first.split("+"):
        v = safe_float(part)
        if v:
            total += v
    return total


TDD_BANDS = {38, 39, 40, 41, 42, 43}


def earfcn_to_band(earfcn: int) -> Optional[int]:
    """Map global LTE EARFCNs to E-UTRA band numbers."""
    ranges = [
        (0, 599, 1),
        (600, 1199, 2),
        (1200, 1949, 3),
        (1950, 2399, 4),
        (2400, 2649, 5),
        (2750, 3449, 7),
        (3450, 3799, 8),
        (5010, 5179, 12),
        (5180, 5279, 13),
        (5730, 5849, 17),
        (6150, 6449, 20),
        (8040, 8689, 25),
        (8690, 9039, 26),
        (9210, 9659, 28),
        (9920, 10359, 32),
        (37750, 38249, 38),
        (38250, 38649, 39),
        (38650, 39649, 40),
        (39650, 41589, 41),
        (41590, 43589, 42),
        (43590, 45589, 43),
        (66436, 67335, 66),
    ]
    for lo, hi, band in ranges:
        if lo <= earfcn <= hi:
            return band
    return None


def clear_line(msg: str) -> None:
    print(f"\r{msg:<78}", end="", flush=True)


# --- Data Models ---
@dataclass
class ConfigCandidate:
    label: str
    mode_hex: str
    band_lock_enabled: bool
    bands_4g: List[int] = field(default_factory=list)
    cell_lock_enabled: bool = False
    cell_earfcn: str = ""
    cell_pci: str = ""

    def describe(self) -> str:
        mode = MODE_NAMES.get(self.mode_hex.upper(), self.mode_hex)
        if self.band_lock_enabled and self.bands_4g:
            band_part = "Band " + "+".join(str(b) for b in sorted(self.bands_4g))
        else:
            band_part = "Band Lock OFF"
        if self.cell_lock_enabled and self.cell_earfcn:
            cell_part = f"Cell Lock {self.cell_earfcn}/{self.cell_pci}"
        else:
            cell_part = "Cell Unlocked"
        return f"{mode} | {band_part} | {cell_part}"


@dataclass
class TestResult:
    config: ConfigCandidate
    runs: List[Dict[str, str]]
    score: float
    avg_rsrp: Optional[float]
    avg_rsrq: Optional[float]
    avg_sinr: Optional[float]
    avg_cqi: Optional[float]
    best_bw: float
    bands_seen: str
    pci_seen: str
    enodeb_seen: str
    consistent: bool


# --- Router HTTP Client ---
class RouterClient:
    def __init__(self, host: str, timeout: float = 15.0) -> None:
        host = host.strip()
        if not host.startswith(("http://", "https://")):
            host = "http://" + host
        self.base_url = host.rstrip("/")
        self.cgi_url = f"{self.base_url}/cgi-bin/http.cgi"
        self.timeout = timeout
        self.session_id = ""
        self.token = ""

    def _post(self, payload: Dict[str, Any], require_auth: bool = True) -> Dict[str, Any]:
        body = dict(payload)
        method = body.get("method", "GET")
        body.setdefault("language", "EN")
        body.setdefault("sessionId", self.session_id if require_auth else body.get("sessionId", ""))
        if method == "POST" and require_auth and self.token:
            body.setdefault("token", self.token)

        data = json.dumps(body).encode("utf-8")
        req = urllib.request.Request(
            self.cgi_url,
            data=data,
            headers={"Content-Type": "application/json", "Accept": "application/json, text/plain, */*"},
            method="POST",
        )
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read().decode("utf-8", errors="replace").strip()
        except urllib.error.URLError as exc:
            raise RuntimeError(f"Could not reach router at {self.base_url}: {exc}") from exc

        if not raw:
            return {}
        try:
            parsed = json.loads(raw)
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"Unexpected router response: {raw[:200]}") from exc

        if isinstance(parsed, dict) and parsed.get("token"):
            self.token = str(parsed["token"])
        return parsed if isinstance(parsed, dict) else {}

    def login(self, username: str, password: str) -> None:
        tok_resp = self._post(
            {"cmd": CMD_GET_NEXT_LOGIN_TIME, "method": "GET", "sessionId": ""},
            require_auth=False,
        )
        login_token = str(tok_resp.get("token", ""))
        if not login_token:
            raise RuntimeError("Router did not return a login token. Is this a supported ZLT/Tozed modem?")

        digest = hashlib.sha256((login_token + password).encode("utf-8")).hexdigest()
        client_sid = secrets.token_hex(32)
        resp = self._post(
            {
                "cmd": CMD_LOGIN,
                "method": "POST",
                "sessionId": client_sid,
                "username": username,
                "passwd": digest,
                "isAutoUpgrade": "0",
                "subcmd": 0,
            },
            require_auth=False,
        )
        if resp.get("login_fail") == "fail" or resp.get("login_fail2") == "fail":
            left = resp.get("login_times", "?")
            raise RuntimeError(f"Login failed (attempts info: {left}). Check username/password.")
        if not resp.get("success"):
            raise RuntimeError(f"Login rejected by router: {resp}")

        self.session_id = str(resp.get("sessionId") or client_sid)
        self.token = str(resp.get("token") or login_token)

    def logout(self) -> None:
        if not self.session_id:
            return
        try:
            self._post({"cmd": CMD_LOGOUT, "method": "POST"})
        except Exception:
            pass

    def get_network_info(self) -> Dict[str, str]:
        resp = self._post({"cmd": CMD_SYS_INFO_NETWORK, "method": "GET"})
        return {
            "mode": str(resp.get("network_type_str") or "-"),
            "operator": str(resp.get("network_operator") or "-"),
            "rsrp": str(resp.get("RSRP") or "-"),
            "rssi": str(resp.get("RSSI") or "-"),
            "rsrq": str(resp.get("RSRQ") or "-"),
            "sinr": str(resp.get("SINR") or "-"),
            "pci": str(resp.get("PCI") or "-"),
            "earfcn": str(resp.get("FREQ") or "-"),
            "enodeb": str(resp.get("ENODEBID") or "-"),
            "cell_id": str(resp.get("CELL_ID") or "-"),
            "cqi": str(resp.get("CQI") or "-"),
            "ul_mcs": str(resp.get("ul_mcs") or "-"),
            "dl_mcs": str(resp.get("dl_mcs") or "-"),
            "bandwidth": str(resp.get("bandwidth") or "-"),
            "band": str(resp.get("currentband") or "-"),
            "ul_qam": str(resp.get("max_ul_qam") or "-"),
            "dl_qam": str(resp.get("max_dl_qam") or "-"),
            "rank": str(resp.get("rank_4g") or "-"),
            "rsrp_5g": str(resp.get("RSRP_5G") or "-"),
            "sinr_5g": str(resp.get("SINR_5G") or "-"),
        }

    def get_neighbors(
        self, scans: int = 40, interval: float = 1.0
    ) -> Tuple[List[Dict[str, Any]], List[Dict[str, Any]], int]:
        lte_seen: Dict[Tuple[str, str], Dict[str, Any]] = {}
        nr_seen: Dict[Tuple[str, str], Dict[str, Any]] = {}
        distinct_states = set()

        for i in range(scans):
            resp = self._post({"cmd": CMD_GET_NEIGHBOR_INFO, "method": "GET"})
            lte_raw = str(resp.get("lte_info") or "")
            nr_raw = str(resp.get("nr_info") or "")
            distinct_states.add((lte_raw, nr_raw))
            self._merge_neighbors(lte_seen, lte_raw)
            self._merge_neighbors(nr_seen, nr_raw)
            clear_line(
                f"  Scanning neighbors ({i + 1}/{scans}) — "
                f"{len(lte_seen)} 4G / {len(nr_seen)} 5G cells, "
                f"{len(distinct_states)} scan cycles..."
            )
            if i + 1 < scans:
                time.sleep(interval)
        print()

        lte_list = sorted(lte_seen.values(), key=lambda c: (c["max_sinr"], c["max_rsrp"], c["count"]), reverse=True)
        nr_list = sorted(nr_seen.values(), key=lambda c: (c["max_sinr"], c["max_rsrp"], c["count"]), reverse=True)
        return lte_list, nr_list, len(distinct_states)

    @staticmethod
    def _merge_neighbors(bucket: Dict[Tuple[str, str], Dict[str, Any]], raw: str) -> None:
        if not raw:
            return
        for entry in raw.split(";"):
            parts = [p.strip() for p in entry.split(",")]
            if len(parts) < 5 or not parts[0] or not parts[1]:
                continue
            arfcn, pci = parts[0], parts[1]
            rsrp = safe_float(parts[2])
            rsrq = safe_float(parts[3])
            sinr = safe_float(parts[4])
            key = (arfcn, pci)
            if key not in bucket:
                bucket[key] = {
                    "earfcn": arfcn,
                    "pci": pci,
                    "count": 0,
                    "max_rsrp": rsrp if rsrp is not None else -999.0,
                    "max_rsrq": rsrq if rsrq is not None else -999.0,
                    "max_sinr": sinr if sinr is not None else -999.0,
                }
            item = bucket[key]
            item["count"] += 1
            if rsrp is not None and rsrp > item["max_rsrp"]:
                item["max_rsrp"] = rsrp
            if rsrq is not None and rsrq > item["max_rsrq"]:
                item["max_rsrq"] = rsrq
            if sinr is not None and sinr > item["max_sinr"]:
                item["max_sinr"] = sinr

    def get_network_mode(self) -> Dict[str, Any]:
        return self._post({"cmd": CMD_NETWORKSET_MODE_MT2731, "method": "GET"})

    def set_network_mode(self, mode_hex: str) -> None:
        self._post({"cmd": CMD_NETWORKSET_MODE_MT2731, "method": "POST", "networkMode": mode_hex.upper()})

    def get_band_lock(self) -> Dict[str, Any]:
        return self._post({"cmd": CMD_LOCK_BAND, "method": "GET"})

    def set_band_lock(
        self,
        band_4g_enabled: bool,
        bands_4g: List[int],
        band_5g_enabled: bool = False,
        bands_5g_hex: str = "",
    ) -> None:
        self._post(
            {
                "cmd": CMD_LOCK_BAND,
                "method": "POST",
                "band5gRadio": "1" if band_5g_enabled else "0",
                "band4gRadio": "1" if band_4g_enabled else "0",
                "lock5gBand": bands_5g_hex,
                "lock4gBand": bands_to_hex(bands_4g) if band_4g_enabled else "",
            }
        )

    def get_cell_lock(self) -> Dict[str, Any]:
        return self._post({"cmd": CMD_LOCK_PHY_CELL, "method": "GET"})

    def set_cell_lock_4g(self, enabled: bool, earfcn: str = "", pci: str = "") -> None:
        self._post(
            {
                "cmd": CMD_LOCK_PHY_CELL,
                "method": "POST",
                "subcmd": 0,
                "lte_lock_sw": "1" if enabled else "0",
                "lte_lock_freq": str(earfcn) if enabled else "",
                "lte_lock_pci": str(pci) if enabled else "",
            }
        )

    def rescan(self) -> None:
        self._post({"cmd": CMD_RESCAN_NETWORK, "method": "GET"})

    def wait_for_signal(self, wait_seconds: float = 8.0, retries: int = 3) -> Dict[str, str]:
        time.sleep(wait_seconds)
        info = self.get_network_info()
        for _ in range(retries):
            if info.get("rsrp", "-") != "-" and info.get("operator", "-") != "-":
                return info
            time.sleep(3.0)
            info = self.get_network_info()
        return info

    def apply_config(self, cfg: ConfigCandidate, research_times: int = 1, wait_sec: float = 7.0) -> List[Dict[str, str]]:
        # 1. Network Mode
        self.set_network_mode(cfg.mode_hex)
        time.sleep(1.5)
        # 2. 4G Band Lock
        self.set_band_lock(cfg.band_lock_enabled, cfg.bands_4g, band_5g_enabled=False, bands_5g_hex="")
        time.sleep(1.5)
        # 3. 4G Cell Lock
        self.set_cell_lock_4g(cfg.cell_lock_enabled, cfg.cell_earfcn, cfg.cell_pci)
        time.sleep(2.0)

        readings: List[Dict[str, str]] = []
        for _ in range(max(1, research_times)):
            try:
                self.rescan()
            except Exception:
                # Re-scan can briefly drop the socket while the modem re-registers
                pass
            readings.append(self.wait_for_signal(wait_seconds=wait_sec))
        return readings


# --- Backup / Revert ---
def capture_baseline(client: RouterClient) -> Dict[str, Any]:
    nm = client.get_network_mode()
    bl = client.get_band_lock()
    cl = client.get_cell_lock()
    sig = client.get_network_info()
    baseline = {
        "captured_at": time.strftime("%Y-%m-%d %H:%M:%S"),
        "network_mode": str(nm.get("networkMode") or "1C").upper(),
        "display_mode": str(nm.get("display_mode") or "1C").upper(),
        "band_4g_switch": str(bl.get("band_4g_switch") or "0") == "1",
        "band_4g_mask": str(bl.get("band_4g_mask") or ""),
        "band_4g_list": hex_to_bands(str(bl.get("band_4g_mask") or "")),
        "supported_bands_4g": hex_to_bands(str(bl.get("all_band_4g") or "")),
        "band_5g_switch": str(bl.get("band_5g_switch") or "0") == "1",
        "band_5g_mask": str(bl.get("band_5g_mask") or ""),
        "supported_bands_5g": hex_to_bands(str(bl.get("all_band_5g") or "")),
        "lte_lock_sw": str(cl.get("lte_lock_sw") or "0") == "1",
        "lte_lock_freq": str(cl.get("lte_lock_freq") or ""),
        "lte_lock_pci": str(cl.get("lte_lock_pci") or ""),
        "signal": sig,
    }
    try:
        with open(BACKUP_FILE, "w", encoding="utf-8") as fh:
            json.dump(baseline, fh, indent=2)
    except OSError:
        pass
    return baseline


def restore_baseline(client: RouterClient, baseline: Dict[str, Any]) -> Dict[str, str]:
    client.set_network_mode(baseline["network_mode"])
    time.sleep(1.5)
    client.set_band_lock(
        baseline["band_4g_switch"],
        baseline["band_4g_list"],
        baseline["band_5g_switch"],
        baseline["band_5g_mask"],
    )
    time.sleep(1.5)
    client.set_cell_lock_4g(
        baseline["lte_lock_sw"],
        baseline["lte_lock_freq"],
        baseline["lte_lock_pci"],
    )
    time.sleep(2.0)
    try:
        client.rescan()
    except Exception:
        pass
    return client.wait_for_signal(wait_seconds=7.0)


# --- Scoring & Candidate Generation ---
def score_runs(runs: List[Dict[str, str]]) -> Tuple[float, Optional[float], Optional[float], Optional[float], Optional[float], float, bool]:
    rsrps = [v for r in runs if (v := safe_float(r.get("rsrp"))) is not None]
    rsrqs = [v for r in runs if (v := safe_float(r.get("rsrq"))) is not None]
    sinrs = [v for r in runs if (v := safe_float(r.get("sinr"))) is not None]
    cqis = [v for r in runs if (v := safe_float(r.get("cqi"))) is not None]
    bws = [parse_bandwidth_total(r.get("bandwidth", "")) for r in runs]
    pcis = [r.get("pci", "-").split("+")[0] for r in runs if r.get("pci", "-") != "-"]

    if not rsrps:
        return (-999.0, None, None, None, None, 0.0, False)

    avg_rsrp = sum(rsrps) / len(rsrps)
    avg_rsrq = sum(rsrqs) / len(rsrqs) if rsrqs else -20.0
    avg_sinr = sum(sinrs) / len(sinrs) if sinrs else -10.0
    avg_cqi = sum(cqis) / len(cqis) if cqis else 0.0
    best_bw = max(bws) if bws else 0.0
    consistent = len(set(pcis)) == 1 and len(rsrps) == len(runs)

    # Stability-first weighted score:
    # - SINR matters most for stability/packet loss
    # - RSRQ catches tower congestion/interference
    # - RSRP captures raw signal strength
    # - CQI reflects real usable modulation quality
    # - Modest bonus for carrier aggregation bandwidth & cell consistency
    score = (
        avg_sinr * 4.0
        + avg_rsrq * 2.5
        + (avg_rsrp + 110.0) * 1.2
        + avg_cqi * 0.8
        + min(best_bw, 80.0) * 0.06
        + (2.0 if consistent else -1.5)
    )
    return (round(score, 2), round(avg_rsrp, 1), round(avg_rsrq, 1), round(avg_sinr, 1), round(avg_cqi, 1), best_bw, consistent)


def build_candidates(
    baseline: Dict[str, Any],
    neighbors_4g: List[Dict[str, Any]],
    neighbors_5g: Optional[List[Dict[str, Any]]] = None,
    include_cell_locks: bool = True,
    full_scan: bool = False,
) -> List[ConfigCandidate]:
    """Generate router-aware mode, band-lock, and cell-lock permutations for any SIM/carrier."""
    neighbors_5g = neighbors_5g or []
    supported_4g = set(baseline.get("supported_bands_4g") or [])

    def is_supported(band: int) -> bool:
        return not supported_4g or band in supported_4g

    # Discover bands actively used right now or seen in neighbor scans
    detected_bands = set()
    for part in str(baseline["signal"].get("band", "")).split("+"):
        if part.strip().isdigit() and is_supported(int(part.strip())):
            detected_bands.add(int(part.strip()))
    for n in neighbors_4g:
        try:
            b = earfcn_to_band(int(n["earfcn"]))
            if b and is_supported(b):
                detected_bands.add(b)
        except ValueError:
            pass

    # If few bands were detected, supplement with common router-supported FDD bands
    if len(detected_bands) < 3:
        for fallback in (1, 3, 7, 20, 28, 8, 5):
            if is_supported(fallback):
                detected_bands.add(fallback)
            if len(detected_bands) >= 3:
                break

    core_bands = sorted(detected_bands)
    has_tdd_support = bool(supported_4g & TDD_BANDS) if supported_4g else False
    has_5g_signal = bool(neighbors_5g) or (
        safe_float(baseline["signal"].get("rsrp_5g")) is not None
    )

    seen_keys = set()
    candidates: List[ConfigCandidate] = []

    def add_candidate(cfg: ConfigCandidate) -> None:
        key = (
            cfg.mode_hex.upper(),
            cfg.band_lock_enabled,
            tuple(sorted(cfg.bands_4g)) if cfg.band_lock_enabled else (),
            cfg.cell_lock_enabled,
            cfg.cell_earfcn if cfg.cell_lock_enabled else "",
            cfg.cell_pci if cfg.cell_lock_enabled else "",
        )
        if key not in seen_keys:
            seen_keys.add(key)
            candidates.append(cfg)

    # 1. Unlocked Network Mode tests
    add_candidate(ConfigCandidate("4G Only (unlocked)", "4", False))
    add_candidate(ConfigCandidate("4G FDD Only (unlocked)", "20", False))
    if has_tdd_support:
        add_candidate(ConfigCandidate("4G TDD Only (unlocked)", "40", False))
    if has_5g_signal:
        add_candidate(ConfigCandidate("5G (SA+NSA)/4G (unlocked)", "1C", False))
        add_candidate(ConfigCandidate("5G NSA Only (unlocked)", "C", False))
        add_candidate(ConfigCandidate("5G SA Only (unlocked)", "10", False))

    # 2. Single-band locks for all detected bands (no artificial 3-band cap)
    for b in core_bands:
        add_candidate(ConfigCandidate(f"4G Only + Band {b}", "4", True, [b]))

    # 3. Multi-band combinations of detected bands (pairs, triples, and full set)
    # Limit pair/triple expansion to top 5 detected bands to keep runtime practical
    combo_pool = core_bands[:5]
    for r in (2, 3):
        if len(combo_pool) >= r:
            for combo in itertools.combinations(combo_pool, r):
                label = "+".join(str(x) for x in combo)
                add_candidate(ConfigCandidate(f"4G Only + Band {label}", "4", True, list(combo)))
    if len(core_bands) >= 4:
        label = "+".join(str(x) for x in core_bands)
        add_candidate(ConfigCandidate(f"4G Only + Band {label}", "4", True, list(core_bands)))

    # 4. Full scan mode: also test all other router-supported bands (FDD + TDD)
    if full_scan and supported_4g:
        extra_bands = sorted(supported_4g - set(core_bands))
        for b in extra_bands:
            add_candidate(ConfigCandidate(f"4G Only + Band {b}", "4", True, [b]))
        supported_tdd = sorted(supported_4g & TDD_BANDS)
        if len(supported_tdd) >= 2:
            label = "+".join(str(x) for x in supported_tdd)
            add_candidate(ConfigCandidate(f"4G Only + TDD ({label})", "4", True, supported_tdd))

    # 5. Cell Lock tests on the top 3 distinct neighbor cells
    if include_cell_locks and neighbors_4g:
        for n in neighbors_4g[:3]:
            try:
                n_band = earfcn_to_band(int(n["earfcn"]))
            except ValueError:
                n_band = None
            if n_band and is_supported(n_band):
                partner = [b for b in core_bands if b != n_band][:1]
                lock_bands = sorted(set([n_band] + partner))
                add_candidate(
                    ConfigCandidate(
                        f"4G Only + B{'+'.join(map(str, lock_bands))} + Lock {n['earfcn']}/{n['pci']}",
                        "4",
                        True,
                        lock_bands,
                        cell_lock_enabled=True,
                        cell_earfcn=n["earfcn"],
                        cell_pci=n["pci"],
                    )
                )

    return candidates


def fmt_num(val: Optional[float]) -> str:
    return "-" if val is None else f"{val:g}"


def print_results_table(results: List[TestResult], active_idx: int) -> None:
    print()
    print("=" * 98)
    print(f"{'#':>2}  {'Act':<3} {'Configuration':<38} {'Bands (BW)':<14} {'RSRP':>5} {'RSRQ':>5} {'SINR':>5} {'CQI':>4} {'Score':>6}")
    print("-" * 98)
    for idx, res in enumerate(results):
        marker = ">>>" if idx == active_idx else "   "
        bw = f"{int(res.best_bw)}M" if res.best_bw else "-"
        band_bw = f"{res.bands_seen} ({bw})"
        print(
            f"{idx + 1:>2}  {marker} {res.config.label:<38} {band_bw:<14} "
            f"{fmt_num(res.avg_rsrp):>5} {fmt_num(res.avg_rsrq):>5} {fmt_num(res.avg_sinr):>5} "
            f"{fmt_num(res.avg_cqi):>4} {res.score:>6.1f}"
        )
    print("=" * 98)
    print()


def print_live_signal(info: Dict[str, str]) -> None:
    print(
        f"  Live: {info['mode']} | Band {info['band']} ({info['bandwidth']} MHz) | "
        f"EARFCN {info['earfcn']} | PCI {info['pci']} (eNB {info['enodeb']})"
    )
    print(
        f"        RSRP {info['rsrp']} dBm | RSSI {info['rssi']} dBm | "
        f"RSRQ {info['rsrq']} dB | SINR {info['sinr']} dB | CQI {info['cqi']} | "
        f"UL {info['ul_qam']} / DL {info['dl_qam']}"
    )


def interactive_menu(client: RouterClient, results: List[TestResult], baseline: Dict[str, Any]) -> None:
    active_idx = 0
    print(f"\nApplying #1 Best: {results[active_idx].config.describe()}")
    runs = client.apply_config(results[active_idx].config, research_times=1, wait_sec=7.0)
    print_live_signal(runs[-1])

    while True:
        print("\nWhat would you like to do next?")
        print(f"  [n] Next best option      (currently #{active_idx + 1} of {len(results)})")
        print("  [p] Previous option")
        print(f"  [1-{len(results)}] Jump to a specific rank")
        print("  [s] Show comparison table")
        print("  [c] Check live signal")
        print("  [r] Revert to original baseline settings")
        print("  [q] Keep current setting and exit")

        choice = input("\nChoose option: ").strip().lower()
        if choice == "q":
            print(f"\nDone! Keeping active config: {results[active_idx].config.describe()}")
            break
        if choice == "s":
            print_results_table(results, active_idx)
            continue
        if choice == "c":
            print_live_signal(client.get_network_info())
            continue
        if choice == "r":
            print("\nReverting to original baseline settings...")
            sig = restore_baseline(client, baseline)
            print_live_signal(sig)
            print("Original settings restored.")
            active_idx = -1
            continue

        target_idx: Optional[int] = None
        if choice == "n":
            target_idx = (active_idx + 1) % len(results)
        elif choice == "p":
            target_idx = (active_idx - 1) % len(results) if active_idx >= 0 else 0
        elif choice.isdigit():
            num = int(choice)
            if 1 <= num <= len(results):
                target_idx = num - 1

        if target_idx is None:
            print("Invalid choice. Try n, p, a rank number, s, c, r, or q.")
            continue

        active_idx = target_idx
        chosen = results[active_idx]
        print(f"\nApplying #{active_idx + 1}: {chosen.config.describe()}")
        runs = client.apply_config(chosen.config, research_times=1, wait_sec=7.0)
        print_live_signal(runs[-1])


def main() -> int:
    print("=" * 64)
    print("  ZLT / Tozed 5G/4G Router Signal Optimizer (v1.0.0)")
    print("=" * 64)
    print("  Changes ONLY: Network Mode, 4G Band Lock, 4G Cell Lock")
    print("  Your internet will briefly disconnect during each test.\n")

    host = input("Router IP [192.168.70.1]: ").strip() or "192.168.70.1"
    username = input("Username [admin]: ").strip() or "admin"
    password = getpass.getpass("Password [admin]: ")
    if password == "":
        password = "admin"

    client = RouterClient(host)
    try:
        print("\nLogging in to router...")
        client.login(username, password)
        print("Logged in successfully.")

        baseline = capture_baseline(client)
        print(f"\nBaseline saved to {BACKUP_FILE}:")
        print(
            f"  Mode: {MODE_NAMES.get(baseline['network_mode'], baseline['network_mode'])} | "
            f"4G Band Lock: {'ON ' + str(baseline['band_4g_list']) if baseline['band_4g_switch'] else 'OFF'} | "
            f"4G Cell Lock: {'ON ' + baseline['lte_lock_freq'] + '/' + baseline['lte_lock_pci'] if baseline['lte_lock_sw'] else 'OFF'}"
        )
        print_live_signal(baseline["signal"])

        print(
            f"  Supported 4G bands: {baseline['supported_bands_4g'] or 'unknown'} | "
            f"Supported 5G bands: {baseline['supported_bands_5g'] or 'none'}"
        )

        scan_str = input("\nNeighbor scan duration in seconds (40 recommended ~4 modem cycles) [40]: ").strip()
        scan_count = int(scan_str) if scan_str.isdigit() and 5 <= int(scan_str) <= 120 else 40
        print(f"\nScanning neighboring cells ({scan_count}s)...")
        neighbors_4g, neighbors_5g, scan_cycles = client.get_neighbors(scans=scan_count, interval=1.0)
        print(f"  Captured {scan_cycles} distinct modem scan cycle(s).")
        if neighbors_4g:
            print("  Top 4G neighbors seen:")
            for n in neighbors_4g[:8]:
                b = earfcn_to_band(int(n["earfcn"])) if n["earfcn"].isdigit() else None
                b_txt = f"B{b}" if b else "?"
                print(
                    f"    EARFCN {n['earfcn']} ({b_txt}) / PCI {n['pci']} | "
                    f"RSRP {fmt_num(n['max_rsrp'])} | RSRQ {fmt_num(n['max_rsrq'])} | "
                    f"SINR {fmt_num(n['max_sinr'])} | seen {n['count']}x"
                )
        else:
            print("  No 4G neighbor cells reported.")
        print(f"  5G neighbors reported: {len(neighbors_5g)}")

        mode_choice = input("\nScan mode — [Q]uick (detected bands) or [F]ull (all router-supported bands)? [Q/f]: ").strip().lower()
        full_scan = mode_choice == "f"
        include_cell = input("Include Cell Lock tests on top 3 neighbors? [Y/n]: ").strip().lower() != "n"
        research_str = input("Re-searches per config (2 recommended for carrier aggregation) [2]: ").strip()
        research_times = int(research_str) if research_str.isdigit() and 1 <= int(research_str) <= 5 else 2

        candidates = build_candidates(
            baseline,
            neighbors_4g,
            neighbors_5g=neighbors_5g,
            include_cell_locks=include_cell,
            full_scan=full_scan,
        )
        print(f"\nTesting {len(candidates)} configurations ({research_times} re-search each)...\n")

        results: List[TestResult] = []
        for idx, cfg in enumerate(candidates, start=1):
            print(f"[{idx}/{len(candidates)}] Testing: {cfg.label} ...")
            runs = client.apply_config(cfg, research_times=research_times, wait_sec=6.5)
            score, avg_rsrp, avg_rsrq, avg_sinr, avg_cqi, best_bw, consistent = score_runs(runs)
            last = runs[-1]
            res = TestResult(
                config=cfg,
                runs=runs,
                score=score,
                avg_rsrp=avg_rsrp,
                avg_rsrq=avg_rsrq,
                avg_sinr=avg_sinr,
                avg_cqi=avg_cqi,
                best_bw=best_bw,
                bands_seen=last.get("band", "-"),
                pci_seen=last.get("pci", "-"),
                enodeb_seen=last.get("enodeb", "-"),
                consistent=consistent,
            )
            results.append(res)
            print(
                f"       -> Band {res.bands_seen} ({int(res.best_bw)}M) | "
                f"RSRP {fmt_num(res.avg_rsrp)} | RSRQ {fmt_num(res.avg_rsrq)} | "
                f"SINR {fmt_num(res.avg_sinr)} | CQI {fmt_num(res.avg_cqi)} | Score {res.score:.1f}"
            )

        results.sort(key=lambda r: r.score, reverse=True)
        print_results_table(results, active_idx=0)
        interactive_menu(client, results, baseline)
        return 0
    except KeyboardInterrupt:
        print("\nInterrupted by user.")
        if os.path.exists(BACKUP_FILE):
            print(f"Your original settings are saved in {BACKUP_FILE}.")
        return 130
    except Exception as exc:
        print(f"\nError: {exc}")
        return 1
    finally:
        client.logout()


if __name__ == "__main__":
    sys.exit(main())
