# ZLT / Tozed 5G/4G Router Signal Optimizer

A lightweight, **zero-dependency** command-line tool for **ZLT / Tozed 5G/4G Wireless Routers** (tested on firmware `1.5.13`, `/cgi-bin/http.cgi` web API).

It automatically tests combinations of **Network Mode**, **4G Band Lock**, and **4G Physical Cell Lock**, performs network re-searches so carrier aggregation (`4G+`) can settle, scores every option for **signal stability**, applies the **#1 best configuration**, and lets you **step through the next-best options** interactively or **revert to your original settings** anytime.

> **Disclaimer:** Testing temporarily disconnects your router's mobile data while switching bands/modes. This tool only touches **Network Mode**, **4G Band Lock**, **4G Physical Cell Lock**, and **Re-search Network**. Always keep the generated `backup_baseline.json` file if you want to revert later.

---

## Features

- **No Chrome or browser automation needed** — talks directly to `http://<router-ip>/cgi-bin/http.cgi`.
- **Zero external dependencies** — runs with standard Python 3.8+ (or standalone `.exe` / Mac binary from Releases).
- **Automatic baseline backup** (`backup_baseline.json`) and 1-key **Revert** (`r`).
- **Neighbor cell scan** to spot the strongest visible 4G/5G towers.
- **Multi-search carrier aggregation testing** (defaults to 2 re-searches per config so the modem can aggregate newly discovered bands).
- **Interactive Next-Best Switcher** after applying #1:
  - `[n]` — Apply **next best** configuration (`#2`, `#3`, ...)
  - `[p]` — Apply **previous** configuration
  - `[1-N]` — Jump to any ranked configuration
  - `[s]` — Show full ranked comparison table
  - `[c]` — Check live signal parameters
  - `[r]` — Revert to original baseline settings
  - `[q]` — Keep current config and exit

---

## Supported Devices

Tested on:
- **ZLT X28 / Tozed 5G/4G Wireless Router** (Firmware **`1.5.13`**, `/cgi-bin/http.cgi` JSON API)

Other ZLT / Tozed routers that use the same `http.cgi` web UI may also work.

---

## How to Run

### Option A: Download Pre-built App (Windows / Mac)
1. Go to the **Releases** page of this GitHub repository.
2. Download:
   - **Windows:** `zlt-optimizer-windows.exe` — double-click to run.
   - **macOS:** `zlt-optimizer-macos` — open Terminal and run:
     ```bash
     chmod +x ~/Downloads/zlt-optimizer-macos
     ~/Downloads/zlt-optimizer-macos
     ```

### Option B: Run from Python Source
Requires Python 3.8+ (no `pip install` needed):
```bash
python3 zlt_optimizer.py
```

When prompted, enter your:
- **Router IP** (press Enter for `192.168.70.1`)
- **Username** (press Enter for `admin`)
- **Password** (press Enter for `admin`)

---


---

## License

MIT License — see [LICENSE](LICENSE).
