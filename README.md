# ZLT / Tozed 5G/4G Router Signal Optimizer

A lightweight, **zero-dependency** command-line tool written in **Go** for **ZLT / Tozed 5G/4G Wireless Routers** (tested on firmware `1.5.13`, `/cgi-bin/http.cgi` web API).

It automatically tests combinations of **Network Mode**, **4G Band Lock**, and **4G Physical Cell Lock**, performs network re-searches so carrier aggregation (`4G+`) can settle, ranks every option for **signal stability**, applies the **#1 best configuration**, and lets you **step through the next-best options** interactively or **revert to your original settings** anytime.

> **Disclaimer:** Testing temporarily disconnects your router's mobile data while switching bands/modes. This tool only touches **Network Mode**, **4G Band Lock**, **4G Physical Cell Lock**, and **Re-search Network**. Keep the generated `backup_baseline.json` file if you want to revert later.

---

## Features

- **Cross-platform single binary** — GitHub Actions builds **Windows (64-bit)**, **macOS (Apple Silicon)**, and **macOS (Intel)** simultaneously in ~15 seconds on `ubuntu-latest` (no flaky macOS queues!).
- **No browser needed** — talks directly to `http://<router-ip>/cgi-bin/http.cgi`.
- **Automatic baseline backup** (`backup_baseline.json`) and 1-key **Revert** (`r`).
- **Multi-cycle neighbor cell scan** (default `40s` / ~4 modem scan cycles, configurable).
- **SIM & carrier-agnostic band detection:** filters candidates against the router's actual supported 4G bands (`all_band_4g`), supports **Quick** (detected bands, no 3-band cap) and **Full** (all router-supported FDD & TDD bands) modes, auto-includes `4G TDD Only` when TDD is supported, and auto-includes `5G` modes when 5G signal/neighbors are present.
- **Top 3 Cell Lock tests** + multi-search carrier aggregation testing.
- **Interactive Next-Best Switcher** after applying #1:
  - `[n]` — Apply **next best** configuration (`#2`, `#3`, ...)
  - `[p]` — Apply **previous** configuration
  - `[1-N]` — Jump to any ranked configuration
  - `[s]` — Show full ranked comparison table
  - `[c]` — Check live signal parameters
  - `[r]` — Revert to original baseline settings
  - `[q]` — Keep current config and exit

---

## Download & Run

Download the latest binary from the **Releases** page:

- **Windows:** `zlt-optimizer-windows.exe` — double-click to run.
- **macOS (M1/M2/M3/M4):** `zlt-optimizer-macos-arm64`
- **macOS (Intel):** `zlt-optimizer-macos-amd64`

On macOS, open Terminal and run:
```bash
chmod +x ~/Downloads/zlt-optimizer-macos-arm64
~/Downloads/zlt-optimizer-macos-arm64
```
*(If macOS shows an "unidentified developer" warning, run `xattr -d com.apple.quarantine ~/Downloads/zlt-optimizer-macos-arm64` or right-click → Open.)*

---

## Supported Devices

Tested on:
- **ZLT X28 / Tozed 5G/4G Wireless Router** (Firmware **`1.5.13`**, `/cgi-bin/http.cgi` JSON API)

---

## Build from Source

Requires Go 1.22+:
```bash
go build -o zlt-optimizer .
./zlt-optimizer
```

---

## License

MIT License — see [LICENSE](LICENSE).
