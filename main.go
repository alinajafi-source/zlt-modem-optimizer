package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	cmdLockPhyCell          = 160
	cmdLockBand             = 161
	cmdSysInfoNetwork       = 205
	cmdGetNextLoginTime     = 232
	cmdLogin                = 100
	cmdLogout               = 101
	cmdNetworkSetModeMT2731 = 256
	cmdGetNeighborInfo      = 282
	cmdRescanNetwork        = 288
	backupFile              = "backup_baseline.json"
)

var modeNames = map[string]string{
	"1":  "2G Only",
	"2":  "3G Only",
	"3":  "3G/2G",
	"4":  "4G Only",
	"6":  "4G/3G",
	"7":  "4G/3G/2G",
	"C":  "5G NSA Only",
	"10": "5G SA Only",
	"1C": "5G (SA+NSA)/4G (Auto)",
	"20": "4G FDD Only",
	"40": "4G TDD Only",
	"E":  "5G NSA/4G/3G",
	"F":  "5G NSA/4G/3G/2G",
	"1E": "5G SA+NSA/4G/3G",
	"1F": "5G SA+NSA/4G/3G/2G",
}

var tddBands = map[int]bool{
	38: true, 39: true, 40: true, 41: true, 42: true, 43: true,
}

type earfcnRange struct {
	lo, hi, band int
}

var lteEarfcnRanges = []earfcnRange{
	{0, 599, 1},
	{600, 1199, 2},
	{1200, 1949, 3},
	{1950, 2399, 4},
	{2400, 2649, 5},
	{2750, 3449, 7},
	{3450, 3799, 8},
	{5010, 5179, 12},
	{5180, 5279, 13},
	{5730, 5849, 17},
	{6150, 6449, 20},
	{8040, 8689, 25},
	{8690, 9039, 26},
	{9210, 9659, 28},
	{9920, 10359, 32},
	{37750, 38249, 38},
	{38250, 38649, 39},
	{38650, 39649, 40},
	{39650, 41589, 41},
	{41590, 43589, 42},
	{43590, 45589, 43},
	{66436, 67335, 66},
}

func earfcnToBand(earfcn int) (int, bool) {
	for _, r := range lteEarfcnRanges {
		if earfcn >= r.lo && earfcn <= r.hi {
			return r.band, true
		}
	}
	return 0, false
}

func bandsToHex(bands []int) string {
	mask := new(big.Int)
	for _, b := range bands {
		if b >= 1 && b <= 128 {
			mask.SetBit(mask, b-1, 1)
		}
	}
	if mask.Sign() == 0 {
		return ""
	}
	return mask.Text(16)
}

func hexToBands(hexStr string) []int {
	s := strings.TrimSpace(hexStr)
	if s == "" {
		return nil
	}
	mask := new(big.Int)
	if _, ok := mask.SetString(s, 16); !ok || mask.Sign() == 0 {
		return nil
	}
	var out []int
	bitLen := mask.BitLen()
	for i := 0; i < bitLen; i++ {
		if mask.Bit(i) == 1 {
			out = append(out, i+1)
		}
	}
	return out
}

func strVal(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func strOrDash(m map[string]any, key string) string {
	s := strVal(m, key)
	if s == "" {
		return "-"
	}
	return s
}

func safeFloat(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.Split(raw, "/")[0])
	if s == "" || s == "-" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func hasFloat(raw string) bool {
	_, ok := safeFloat(raw)
	return ok
}

func parseBandwidthTotal(bwStr string) float64 {
	first := strings.TrimSpace(strings.Split(bwStr, "/")[0])
	if first == "" || first == "-" {
		return 0
	}
	var total float64
	for _, p := range strings.Split(first, "+") {
		if v, ok := safeFloat(p); ok {
			total += v
		}
	}
	return total
}

func fmtOpt(val float64, ok bool) string {
	if !ok {
		return "-"
	}
	return strconv.FormatFloat(val, 'g', 4, 64)
}

func joinBands(bands []int) string {
	parts := make([]string, len(bands))
	for i, b := range bands {
		parts[i] = strconv.Itoa(b)
	}
	return strings.Join(parts, "+")
}

func sortedUniqueInts(in []int) []int {
	seen := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

func combinations(pool []int, r int) [][]int {
	if r <= 0 || r > len(pool) {
		return nil
	}
	var res [][]int
	cur := make([]int, r)
	var backtrack func(start, depth int)
	backtrack = func(start, depth int) {
		if depth == r {
			cp := make([]int, r)
			copy(cp, cur)
			res = append(res, cp)
			return
		}
		for i := start; i <= len(pool)-(r-depth); i++ {
			cur[depth] = pool[i]
			backtrack(i+1, depth+1)
		}
	}
	backtrack(0, 0)
	return res
}

func randomHex(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- Data Models ---

type NeighborCell struct {
	EARFCN  string
	PCI     string
	Count   int
	MaxRSRP float64
	MaxRSRQ float64
	MaxSINR float64
}

type SignalInfo struct {
	Mode      string `json:"mode"`
	Operator  string `json:"operator"`
	RSRP      string `json:"rsrp"`
	RSSI      string `json:"rssi"`
	RSRQ      string `json:"rsrq"`
	SINR      string `json:"sinr"`
	PCI       string `json:"pci"`
	EARFCN    string `json:"earfcn"`
	ENodeB    string `json:"enodeb"`
	CellID    string `json:"cell_id"`
	CQI       string `json:"cqi"`
	ULMCS     string `json:"ul_mcs"`
	DLMCS     string `json:"dl_mcs"`
	Bandwidth string `json:"bandwidth"`
	Band      string `json:"band"`
	ULQAM     string `json:"ul_qam"`
	DLQAM     string `json:"dl_qam"`
	Rank      string `json:"rank"`
	RSRP5G    string `json:"rsrp_5g"`
	SINR5G    string `json:"sinr_5g"`
}

type Baseline struct {
	CapturedAt       string     `json:"captured_at"`
	NetworkMode      string     `json:"network_mode"`
	DisplayMode      string     `json:"display_mode"`
	Band4GSwitch     bool       `json:"band_4g_switch"`
	Band4GMask       string     `json:"band_4g_mask"`
	Band4GList       []int      `json:"band_4g_list"`
	SupportedBands4G []int      `json:"supported_bands_4g"`
	Band5GSwitch     bool       `json:"band_5g_switch"`
	Band5GMask       string     `json:"band_5g_mask"`
	SupportedBands5G []int      `json:"supported_bands_5g"`
	LTELockSW        bool       `json:"lte_lock_sw"`
	LTELockFreq      string     `json:"lte_lock_freq"`
	LTELockPCI       string     `json:"lte_lock_pci"`
	Signal           SignalInfo `json:"signal"`
}

type ConfigCandidate struct {
	Label           string
	ModeHex         string
	BandLockEnabled bool
	Bands4G         []int
	CellLockEnabled bool
	CellEARFCN      string
	CellPCI         string
}

func (c ConfigCandidate) Describe() string {
	mode := modeNames[strings.ToUpper(c.ModeHex)]
	if mode == "" {
		mode = c.ModeHex
	}
	bandPart := "Band Lock OFF"
	if c.BandLockEnabled && len(c.Bands4G) > 0 {
		bandPart = "Band " + joinBands(sortedUniqueInts(c.Bands4G))
	}
	cellPart := "Cell Unlocked"
	if c.CellLockEnabled && c.CellEARFCN != "" {
		cellPart = fmt.Sprintf("Cell Lock %s/%s", c.CellEARFCN, c.CellPCI)
	}
	return fmt.Sprintf("%s | %s | %s", mode, bandPart, cellPart)
}

type TestResult struct {
	Config     ConfigCandidate
	Runs       []SignalInfo
	Score      float64
	HasSignal  bool
	AvgRSRP    float64
	AvgRSRQ    float64
	AvgSINR    float64
	AvgCQI     float64
	BestBW     float64
	BandsSeen  string
	PCISeen    string
	ENodeBSeen string
	Consistent bool
}

// --- Router HTTP Client ---

type RouterClient struct {
	cgiURL    string
	baseURL   string
	client    *http.Client
	sessionID string
	token     string
}

func NewRouterClient(host string) *RouterClient {
	h := strings.TrimSpace(host)
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "http://" + h
	}
	h = strings.TrimRight(h, "/")
	return &RouterClient{
		baseURL: h,
		cgiURL:  h + "/cgi-bin/http.cgi",
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (rc *RouterClient) post(payload map[string]any, requireAuth bool) (map[string]any, error) {
	body := make(map[string]any, len(payload)+4)
	for k, v := range payload {
		body[k] = v
	}
	method, _ := body["method"].(string)
	if method == "" {
		method = "GET"
		body["method"] = method
	}
	if _, ok := body["language"]; !ok {
		body["language"] = "EN"
	}
	if _, ok := body["sessionId"]; !ok {
		if requireAuth {
			body["sessionId"] = rc.sessionID
		} else {
			body["sessionId"] = ""
		}
	}
	if method == "POST" && requireAuth && rc.token != "" {
		if _, ok := body["token"]; !ok {
			body["token"] = rc.token
		}
	}

	rawReq, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, rc.cgiURL, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := rc.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach router at %s: %w", rc.baseURL, err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(rawResp)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	var parsed map[string]any
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		snippet := string(trimmed)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, fmt.Errorf("unexpected router response: %s", snippet)
	}
	if tok := strVal(parsed, "token"); tok != "" {
		rc.token = tok
	}
	return parsed, nil
}

func (rc *RouterClient) Login(username, password string) error {
	tokResp, err := rc.post(map[string]any{
		"cmd":       cmdGetNextLoginTime,
		"method":    "GET",
		"sessionId": "",
	}, false)
	if err != nil {
		return err
	}
	loginToken := strVal(tokResp, "token")
	if loginToken == "" {
		return errors.New("router did not return a login token (is this a ZLT/Tozed modem?)")
	}

	sum := sha256.Sum256([]byte(loginToken + password))
	digest := hex.EncodeToString(sum[:])
	clientSID := randomHex(32)

	resp, err := rc.post(map[string]any{
		"cmd":           cmdLogin,
		"method":        "POST",
		"sessionId":     clientSID,
		"username":      username,
		"passwd":        digest,
		"isAutoUpgrade": "0",
		"subcmd":        0,
	}, false)
	if err != nil {
		return err
	}
	if strVal(resp, "login_fail") == "fail" || strVal(resp, "login_fail2") == "fail" {
		return fmt.Errorf("login failed (attempts info: %s); check username/password", strOrDash(resp, "login_times"))
	}
	if ok, _ := resp["success"].(bool); !ok {
		return fmt.Errorf("login rejected by router: %v", resp)
	}

	sid := strVal(resp, "sessionId")
	if sid == "" {
		sid = clientSID
	}
	rc.sessionID = sid
	if t := strVal(resp, "token"); t != "" {
		rc.token = t
	} else {
		rc.token = loginToken
	}
	return nil
}

func (rc *RouterClient) Logout() {
	if rc.sessionID == "" {
		return
	}
	_, _ = rc.post(map[string]any{"cmd": cmdLogout, "method": "POST"}, true)
}

func (rc *RouterClient) GetNetworkInfo() (SignalInfo, error) {
	resp, err := rc.post(map[string]any{"cmd": cmdSysInfoNetwork, "method": "GET"}, true)
	if err != nil {
		return SignalInfo{}, err
	}
	return SignalInfo{
		Mode:      strOrDash(resp, "network_type_str"),
		Operator:  strOrDash(resp, "network_operator"),
		RSRP:      strOrDash(resp, "RSRP"),
		RSSI:      strOrDash(resp, "RSSI"),
		RSRQ:      strOrDash(resp, "RSRQ"),
		SINR:      strOrDash(resp, "SINR"),
		PCI:       strOrDash(resp, "PCI"),
		EARFCN:    strOrDash(resp, "FREQ"),
		ENodeB:    strOrDash(resp, "ENODEBID"),
		CellID:    strOrDash(resp, "CELL_ID"),
		CQI:       strOrDash(resp, "CQI"),
		ULMCS:     strOrDash(resp, "ul_mcs"),
		DLMCS:     strOrDash(resp, "dl_mcs"),
		Bandwidth: strOrDash(resp, "bandwidth"),
		Band:      strOrDash(resp, "currentband"),
		ULQAM:     strOrDash(resp, "max_ul_qam"),
		DLQAM:     strOrDash(resp, "max_dl_qam"),
		Rank:      strOrDash(resp, "rank_4g"),
		RSRP5G:    strOrDash(resp, "RSRP_5G"),
		SINR5G:    strOrDash(resp, "SINR_5G"),
	}, nil
}

func mergeNeighbors(bucket map[string]*NeighborCell, raw string) {
	if raw == "" {
		return
	}
	for _, entry := range strings.Split(raw, ";") {
		parts := strings.Split(entry, ",")
		if len(parts) < 5 {
			continue
		}
		arfcn := strings.TrimSpace(parts[0])
		pci := strings.TrimSpace(parts[1])
		if arfcn == "" || pci == "" {
			continue
		}
		rsrp, hasRSRP := safeFloat(parts[2])
		rsrq, hasRSRQ := safeFloat(parts[3])
		sinr, hasSINR := safeFloat(parts[4])

		key := arfcn + "|" + pci
		item, exists := bucket[key]
		if !exists {
			item = &NeighborCell{
				EARFCN:  arfcn,
				PCI:     pci,
				MaxRSRP: -999,
				MaxRSRQ: -999,
				MaxSINR: -999,
			}
			bucket[key] = item
		}
		item.Count++
		if hasRSRP && rsrp > item.MaxRSRP {
			item.MaxRSRP = rsrp
		}
		if hasRSRQ && rsrq > item.MaxRSRQ {
			item.MaxRSRQ = rsrq
		}
		if hasSINR && sinr > item.MaxSINR {
			item.MaxSINR = sinr
		}
	}
}

func sortNeighbors(bucket map[string]*NeighborCell) []NeighborCell {
	out := make([]NeighborCell, 0, len(bucket))
	for _, v := range bucket {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MaxSINR != out[j].MaxSINR {
			return out[i].MaxSINR > out[j].MaxSINR
		}
		if out[i].MaxRSRP != out[j].MaxRSRP {
			return out[i].MaxRSRP > out[j].MaxRSRP
		}
		return out[i].Count > out[j].Count
	})
	return out
}

func (rc *RouterClient) GetNeighbors(scans int, interval time.Duration) ([]NeighborCell, []NeighborCell, int, error) {
	lteSeen := make(map[string]*NeighborCell)
	nrSeen := make(map[string]*NeighborCell)
	states := make(map[string]bool)

	for i := 0; i < scans; i++ {
		resp, err := rc.post(map[string]any{"cmd": cmdGetNeighborInfo, "method": "GET"}, true)
		if err != nil {
			return nil, nil, 0, err
		}
		lteRaw := strVal(resp, "lte_info")
		nrRaw := strVal(resp, "nr_info")
		states[lteRaw+"||"+nrRaw] = true
		mergeNeighbors(lteSeen, lteRaw)
		mergeNeighbors(nrSeen, nrRaw)
		fmt.Printf("\r  Scanning neighbors (%d/%d) — %d 4G / %d 5G cells, %d scan cycles...     ",
			i+1, scans, len(lteSeen), len(nrSeen), len(states))
		if i+1 < scans {
			time.Sleep(interval)
		}
	}
	fmt.Println()
	return sortNeighbors(lteSeen), sortNeighbors(nrSeen), len(states), nil
}

func (rc *RouterClient) GetNetworkMode() (map[string]any, error) {
	return rc.post(map[string]any{"cmd": cmdNetworkSetModeMT2731, "method": "GET"}, true)
}

func (rc *RouterClient) SetNetworkMode(modeHex string) error {
	_, err := rc.post(map[string]any{
		"cmd":         cmdNetworkSetModeMT2731,
		"method":      "POST",
		"networkMode": strings.ToUpper(modeHex),
	}, true)
	return err
}

func (rc *RouterClient) GetBandLock() (map[string]any, error) {
	return rc.post(map[string]any{"cmd": cmdLockBand, "method": "GET"}, true)
}

func (rc *RouterClient) SetBandLock(b4gEnabled bool, bands4g []int, b5gEnabled bool, b5gHex string) error {
	b4gSw := "0"
	b4gHex := ""
	if b4gEnabled {
		b4gSw = "1"
		b4gHex = bandsToHex(bands4g)
	}
	b5gSw := "0"
	if b5gEnabled {
		b5gSw = "1"
	}
	_, err := rc.post(map[string]any{
		"cmd":        cmdLockBand,
		"method":     "POST",
		"band5gRadio": b5gSw,
		"band4gRadio": b4gSw,
		"lock5gBand":  b5gHex,
		"lock4gBand":  b4gHex,
	}, true)
	return err
}

func (rc *RouterClient) GetCellLock() (map[string]any, error) {
	return rc.post(map[string]any{"cmd": cmdLockPhyCell, "method": "GET"}, true)
}

func (rc *RouterClient) SetCellLock4G(enabled bool, earfcn, pci string) error {
	sw := "0"
	f := ""
	p := ""
	if enabled {
		sw = "1"
		f = earfcn
		p = pci
	}
	_, err := rc.post(map[string]any{
		"cmd":           cmdLockPhyCell,
		"method":        "POST",
		"subcmd":        0,
		"lte_lock_sw":   sw,
		"lte_lock_freq": f,
		"lte_lock_pci":  p,
	}, true)
	return err
}

func (rc *RouterClient) Rescan() {
	_, _ = rc.post(map[string]any{"cmd": cmdRescanNetwork, "method": "GET"}, true)
}

func (rc *RouterClient) WaitForSignal(wait time.Duration, retries int) SignalInfo {
	time.Sleep(wait)
	info, err := rc.GetNetworkInfo()
	if err == nil && info.RSRP != "-" && info.Operator != "-" {
		return info
	}
	for i := 0; i < retries; i++ {
		time.Sleep(3 * time.Second)
		if next, err2 := rc.GetNetworkInfo(); err2 == nil {
			info = next
			if info.RSRP != "-" && info.Operator != "-" {
				return info
			}
		}
	}
	return info
}

func (rc *RouterClient) ApplyConfig(cfg ConfigCandidate, researchTimes int, wait time.Duration) ([]SignalInfo, error) {
	if err := rc.SetNetworkMode(cfg.ModeHex); err != nil {
		return nil, err
	}
	time.Sleep(1500 * time.Millisecond)
	if err := rc.SetBandLock(cfg.BandLockEnabled, cfg.Bands4G, false, ""); err != nil {
		return nil, err
	}
	time.Sleep(1500 * time.Millisecond)
	if err := rc.SetCellLock4G(cfg.CellLockEnabled, cfg.CellEARFCN, cfg.CellPCI); err != nil {
		return nil, err
	}
	time.Sleep(2 * time.Second)

	if researchTimes < 1 {
		researchTimes = 1
	}
	readings := make([]SignalInfo, 0, researchTimes)
	for i := 0; i < researchTimes; i++ {
		rc.Rescan()
		readings = append(readings, rc.WaitForSignal(wait, 3))
	}
	return readings, nil
}

// --- Baseline Backup / Restore ---

func captureBaseline(rc *RouterClient) (Baseline, error) {
	nm, err := rc.GetNetworkMode()
	if err != nil {
		return Baseline{}, err
	}
	bl, err := rc.GetBandLock()
	if err != nil {
		return Baseline{}, err
	}
	cl, err := rc.GetCellLock()
	if err != nil {
		return Baseline{}, err
	}
	sig, err := rc.GetNetworkInfo()
	if err != nil {
		return Baseline{}, err
	}

	netMode := strings.ToUpper(strVal(nm, "networkMode"))
	if netMode == "" {
		netMode = "1C"
	}
	dispMode := strings.ToUpper(strVal(nm, "display_mode"))
	if dispMode == "" {
		dispMode = "1C"
	}
	mask4 := strVal(bl, "band_4g_mask")
	base := Baseline{
		CapturedAt:       time.Now().Format("2006-01-02 15:04:05"),
		NetworkMode:      netMode,
		DisplayMode:      dispMode,
		Band4GSwitch:     strVal(bl, "band_4g_switch") == "1",
		Band4GMask:       mask4,
		Band4GList:       hexToBands(mask4),
		SupportedBands4G: hexToBands(strVal(bl, "all_band_4g")),
		Band5GSwitch:     strVal(bl, "band_5g_switch") == "1",
		Band5GMask:       strVal(bl, "band_5g_mask"),
		SupportedBands5G: hexToBands(strVal(bl, "all_band_5g")),
		LTELockSW:        strVal(cl, "lte_lock_sw") == "1",
		LTELockFreq:      strVal(cl, "lte_lock_freq"),
		LTELockPCI:       strVal(cl, "lte_lock_pci"),
		Signal:           sig,
	}
	if raw, err := json.MarshalIndent(base, "", "  "); err == nil {
		_ = os.WriteFile(backupFile, raw, 0644)
	}
	return base, nil
}

func restoreBaseline(rc *RouterClient, base Baseline) (SignalInfo, error) {
	if err := rc.SetNetworkMode(base.NetworkMode); err != nil {
		return SignalInfo{}, err
	}
	time.Sleep(1500 * time.Millisecond)
	if err := rc.SetBandLock(base.Band4GSwitch, base.Band4GList, base.Band5GSwitch, base.Band5GMask); err != nil {
		return SignalInfo{}, err
	}
	time.Sleep(1500 * time.Millisecond)
	if err := rc.SetCellLock4G(base.LTELockSW, base.LTELockFreq, base.LTELockPCI); err != nil {
		return SignalInfo{}, err
	}
	time.Sleep(2 * time.Second)
	rc.Rescan()
	return rc.WaitForSignal(7*time.Second, 3), nil
}

// --- Scoring & Candidate Generation ---

func scoreRuns(runs []SignalInfo) (score float64, hasSig bool, avgRSRP, avgRSRQ, avgSINR, avgCQI, bestBW float64, consistent bool) {
	var rsrps, rsrqs, sinrs, cqis []float64
	pciSet := make(map[string]bool)
	for _, r := range runs {
		if v, ok := safeFloat(r.RSRP); ok {
			rsrps = append(rsrps, v)
		}
		if v, ok := safeFloat(r.RSRQ); ok {
			rsrqs = append(rsrqs, v)
		}
		if v, ok := safeFloat(r.SINR); ok {
			sinrs = append(sinrs, v)
		}
		if v, ok := safeFloat(r.CQI); ok {
			cqis = append(cqis, v)
		}
		if bw := parseBandwidthTotal(r.Bandwidth); bw > bestBW {
			bestBW = bw
		}
		if r.PCI != "" && r.PCI != "-" {
			pciSet[strings.Split(r.PCI, "+")[0]] = true
		}
	}
	if len(rsrps) == 0 {
		return -999, false, 0, 0, 0, 0, 0, false
	}
	avg := func(xs []float64, def float64) float64 {
		if len(xs) == 0 {
			return def
		}
		var s float64
		for _, v := range xs {
			s += v
		}
		return s / float64(len(xs))
	}
	avgRSRP = avg(rsrps, -120)
	avgRSRQ = avg(rsrqs, -20)
	avgSINR = avg(sinrs, -10)
	avgCQI = avg(cqis, 0)
	consistent = len(pciSet) == 1 && len(rsrps) == len(runs)

	bwClamped := bestBW
	if bwClamped > 80 {
		bwClamped = 80
	}
	consBonus := -1.5
	if consistent {
		consBonus = 2.0
	}
	score = avgSINR*4.0 + avgRSRQ*2.5 + (avgRSRP+110.0)*1.2 + avgCQI*0.8 + bwClamped*0.06 + consBonus
	return score, true, avgRSRP, avgRSRQ, avgSINR, avgCQI, bestBW, consistent
}

func buildCandidates(base Baseline, neighbors4G, neighbors5G []NeighborCell, includeCellLocks, fullScan bool) []ConfigCandidate {
	supported := make(map[int]bool)
	for _, b := range base.SupportedBands4G {
		supported[b] = true
	}
	isSupported := func(b int) bool {
		return len(supported) == 0 || supported[b]
	}

	detectedSet := make(map[int]bool)
	for _, part := range strings.Split(base.Signal.Band, "+") {
		if b, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && isSupported(b) {
			detectedSet[b] = true
		}
	}
	for _, n := range neighbors4G {
		if earfcn, err := strconv.Atoi(n.EARFCN); err == nil {
			if b, ok := earfcnToBand(earfcn); ok && isSupported(b) {
				detectedSet[b] = true
			}
		}
	}
	if len(detectedSet) < 3 {
		for _, fb := range []int{1, 3, 7, 20, 28, 8, 5} {
			if isSupported(fb) {
				detectedSet[fb] = true
			}
			if len(detectedSet) >= 3 {
				break
			}
		}
	}

	coreBands := make([]int, 0, len(detectedSet))
	for b := range detectedSet {
		coreBands = append(coreBands, b)
	}
	sort.Ints(coreBands)

	hasTDD := false
	for b := range supported {
		if tddBands[b] {
			hasTDD = true
			break
		}
	}
	has5G := len(neighbors5G) > 0 || hasFloat(base.Signal.RSRP5G)

	seen := make(map[string]bool)
	var out []ConfigCandidate
	add := func(cfg ConfigCandidate) {
		sorted := sortedUniqueInts(cfg.Bands4G)
		cfg.Bands4G = sorted
		key := fmt.Sprintf("%s|%t|%s|%t|%s|%s",
			strings.ToUpper(cfg.ModeHex), cfg.BandLockEnabled, joinBands(sorted),
			cfg.CellLockEnabled, cfg.CellEARFCN, cfg.CellPCI)
		if !seen[key] {
			seen[key] = true
			out = append(out, cfg)
		}
	}

	// 1. Unlocked Network Modes
	add(ConfigCandidate{Label: "4G Only (unlocked)", ModeHex: "4"})
	add(ConfigCandidate{Label: "4G FDD Only (unlocked)", ModeHex: "20"})
	if hasTDD {
		add(ConfigCandidate{Label: "4G TDD Only (unlocked)", ModeHex: "40"})
	}
	if has5G {
		add(ConfigCandidate{Label: "5G (SA+NSA)/4G (unlocked)", ModeHex: "1C"})
		add(ConfigCandidate{Label: "5G NSA Only (unlocked)", ModeHex: "C"})
		add(ConfigCandidate{Label: "5G SA Only (unlocked)", ModeHex: "10"})
	}

	// 2. Single-band locks for all detected bands
	for _, b := range coreBands {
		add(ConfigCandidate{
			Label:           fmt.Sprintf("4G Only + Band %d", b),
			ModeHex:         "4",
			BandLockEnabled: true,
			Bands4G:         []int{b},
		})
	}

	// 3. Multi-band combinations (pairs, triples, and full detected set)
	pool := coreBands
	if len(pool) > 5 {
		pool = pool[:5]
	}
	for _, r := range []int{2, 3} {
		for _, combo := range combinations(pool, r) {
			add(ConfigCandidate{
				Label:           "4G Only + Band " + joinBands(combo),
				ModeHex:         "4",
				BandLockEnabled: true,
				Bands4G:         combo,
			})
		}
	}
	if len(coreBands) >= 4 {
		add(ConfigCandidate{
			Label:           "4G Only + Band " + joinBands(coreBands),
			ModeHex:         "4",
			BandLockEnabled: true,
			Bands4G:         coreBands,
		})
	}

	// 4. Full scan: every other router-supported band + combined TDD group
	if fullScan && len(base.SupportedBands4G) > 0 {
		var extras []int
		var suppTDD []int
		for _, b := range base.SupportedBands4G {
			if !detectedSet[b] {
				extras = append(extras, b)
			}
			if tddBands[b] {
				suppTDD = append(suppTDD, b)
			}
		}
		sort.Ints(extras)
		for _, b := range extras {
			add(ConfigCandidate{
				Label:           fmt.Sprintf("4G Only + Band %d", b),
				ModeHex:         "4",
				BandLockEnabled: true,
				Bands4G:         []int{b},
			})
		}
		sort.Ints(suppTDD)
		if len(suppTDD) >= 2 {
			add(ConfigCandidate{
				Label:           fmt.Sprintf("4G Only + TDD (%s)", joinBands(suppTDD)),
				ModeHex:         "4",
				BandLockEnabled: true,
				Bands4G:         suppTDD,
			})
		}
	}

	// 5. Cell Lock on top 3 distinct neighbor cells
	if includeCellLocks && len(neighbors4G) > 0 {
		limit := 3
		if len(neighbors4G) < limit {
			limit = len(neighbors4G)
		}
		for _, n := range neighbors4G[:limit] {
			earfcn, err := strconv.Atoi(n.EARFCN)
			if err != nil {
				continue
			}
			nb, ok := earfcnToBand(earfcn)
			if !ok || !isSupported(nb) {
				continue
			}
			lockBands := []int{nb}
			for _, b := range coreBands {
				if b != nb {
					lockBands = append(lockBands, b)
					break
				}
			}
			lockBands = sortedUniqueInts(lockBands)
			add(ConfigCandidate{
				Label:           fmt.Sprintf("4G Only + B%s + Lock %s/%s", joinBands(lockBands), n.EARFCN, n.PCI),
				ModeHex:         "4",
				BandLockEnabled: true,
				Bands4G:         lockBands,
				CellLockEnabled: true,
				CellEARFCN:      n.EARFCN,
				CellPCI:         n.PCI,
			})
		}
	}

	return out
}

// --- UI Helpers ---

func prompt(reader *bufio.Reader, label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	line, _ := reader.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func printLiveSignal(info SignalInfo) {
	fmt.Printf("  Live: %s | Band %s (%s MHz) | EARFCN %s | PCI %s (eNB %s)\n",
		info.Mode, info.Band, info.Bandwidth, info.EARFCN, info.PCI, info.ENodeB)
	fmt.Printf("        RSRP %s dBm | RSSI %s dBm | RSRQ %s dB | SINR %s dB | CQI %s | UL %s / DL %s\n",
		info.RSRP, info.RSSI, info.RSRQ, info.SINR, info.CQI, info.ULQAM, info.DLQAM)
}

func printResultsTable(results []TestResult, activeIdx int) {
	fmt.Println()
	fmt.Println(strings.Repeat("=", 98))
	fmt.Printf("%2s  %-3s %-38s %-14s %5s %5s %5s %4s %6s\n",
		"#", "Act", "Configuration", "Bands (BW)", "RSRP", "RSRQ", "SINR", "CQI", "Score")
	fmt.Println(strings.Repeat("-", 98))
	for i, res := range results {
		marker := "   "
		if i == activeIdx {
			marker = ">>>"
		}
		bw := "-"
		if res.BestBW > 0 {
			bw = fmt.Sprintf("%dM", int(res.BestBW))
		}
		bandBW := fmt.Sprintf("%s (%s)", res.BandsSeen, bw)
		fmt.Printf("%2d  %s %-38s %-14s %5s %5s %5s %4s %6.1f\n",
			i+1, marker, res.Config.Label, bandBW,
			fmtOpt(res.AvgRSRP, res.HasSignal),
			fmtOpt(res.AvgRSRQ, res.HasSignal),
			fmtOpt(res.AvgSINR, res.HasSignal),
			fmtOpt(res.AvgCQI, res.HasSignal),
			res.Score)
	}
	fmt.Println(strings.Repeat("=", 98))
	fmt.Println()
}

func interactiveMenu(reader *bufio.Reader, rc *RouterClient, results []TestResult, base Baseline) {
	if len(results) == 0 {
		return
	}
	activeIdx := 0
	fmt.Printf("\nApplying #1 Best: %s\n", results[activeIdx].Config.Describe())
	runs, err := rc.ApplyConfig(results[activeIdx].Config, 1, 7*time.Second)
	if err != nil {
		fmt.Printf("  Error applying config: %v\n", err)
	} else {
		printLiveSignal(runs[len(runs)-1])
	}

	for {
		fmt.Println("\nWhat would you like to do next?")
		fmt.Printf("  [n] Next best option      (currently #%d of %d)\n", activeIdx+1, len(results))
		fmt.Println("  [p] Previous option")
		fmt.Printf("  [1-%d] Jump to a specific rank\n", len(results))
		fmt.Println("  [s] Show comparison table")
		fmt.Println("  [c] Check live signal")
		fmt.Println("  [r] Revert to original baseline settings")
		fmt.Println("  [q] Keep current setting and exit")

		choice := strings.ToLower(prompt(reader, "\nChoose option", ""))
		switch choice {
		case "q":
			if activeIdx >= 0 && activeIdx < len(results) {
				fmt.Printf("\nDone! Keeping active config: %s\n", results[activeIdx].Config.Describe())
			} else {
				fmt.Println("\nDone! Original baseline settings are active.")
			}
			return
		case "s":
			printResultsTable(results, activeIdx)
		case "c":
			if info, err := rc.GetNetworkInfo(); err != nil {
				fmt.Printf("  Error: %v\n", err)
			} else {
				printLiveSignal(info)
			}
		case "r":
			fmt.Println("\nReverting to original baseline settings...")
			sig, err := restoreBaseline(rc, base)
			if err != nil {
				fmt.Printf("  Error restoring baseline: %v\n", err)
			} else {
				printLiveSignal(sig)
				fmt.Println("Original settings restored.")
				activeIdx = -1
			}
		default:
			target := -1
			if choice == "n" {
				if activeIdx < 0 {
					target = 0
				} else {
					target = (activeIdx + 1) % len(results)
				}
			} else if choice == "p" {
				if activeIdx <= 0 {
					target = len(results) - 1
				} else {
					target = activeIdx - 1
				}
			} else if num, err := strconv.Atoi(choice); err == nil && num >= 1 && num <= len(results) {
				target = num - 1
			}
			if target < 0 {
				fmt.Println("Invalid choice. Try n, p, a rank number, s, c, r, or q.")
				continue
			}
			activeIdx = target
			chosen := results[activeIdx]
			fmt.Printf("\nApplying #%d: %s\n", activeIdx+1, chosen.Config.Describe())
			runs, err := rc.ApplyConfig(chosen.Config, 1, 7*time.Second)
			if err != nil {
				fmt.Printf("  Error applying config: %v\n", err)
			} else {
				printLiveSignal(runs[len(runs)-1])
			}
		}
	}
}

func main() {
	reader := bufio.NewReader(os.Stdin)
	fmt.Println(strings.Repeat("=", 64))
	fmt.Println("  ZLT / Tozed 5G/4G Router Signal Optimizer (v1.0.0 - Go)")
	fmt.Println(strings.Repeat("=", 64))
	fmt.Println("  Changes ONLY: Network Mode, 4G Band Lock, 4G Cell Lock")
	fmt.Println("  Your internet will briefly disconnect during each test.\n")

	host := prompt(reader, "Router IP", "192.168.70.1")
	username := prompt(reader, "Username", "admin")
	password := prompt(reader, "Password", "admin")

	rc := NewRouterClient(host)
	defer rc.Logout()

	fmt.Println("\nLogging in to router...")
	if err := rc.Login(username, password); err != nil {
		fmt.Printf("\nError: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Logged in successfully.")

	base, err := captureBaseline(rc)
	if err != nil {
		fmt.Printf("\nError reading baseline: %v\n", err)
		os.Exit(1)
	}

	b4Txt := "OFF"
	if base.Band4GSwitch {
		b4Txt = fmt.Sprintf("ON %v", base.Band4GList)
	}
	clTxt := "OFF"
	if base.LTELockSW {
		clTxt = fmt.Sprintf("ON %s/%s", base.LTELockFreq, base.LTELockPCI)
	}
	modeTxt := modeNames[base.NetworkMode]
	if modeTxt == "" {
		modeTxt = base.NetworkMode
	}
	fmt.Printf("\nBaseline saved to %s:\n", backupFile)
	fmt.Printf("  Mode: %s | 4G Band Lock: %s | 4G Cell Lock: %s\n", modeTxt, b4Txt, clTxt)
	fmt.Printf("  Supported 4G bands: %v | Supported 5G bands: %v\n", base.SupportedBands4G, base.SupportedBands5G)
	printLiveSignal(base.Signal)

	scanSec := 40
	if s := prompt(reader, "\nNeighbor scan duration in seconds (40 ~4 modem cycles)", "40"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 5 && n <= 120 {
			scanSec = n
		}
	}
	fmt.Printf("\nScanning neighboring cells (%ds)...\n", scanSec)
	neighbors4G, neighbors5G, cycles, err := rc.GetNeighbors(scanSec, time.Second)
	if err != nil {
		fmt.Printf("\nError scanning neighbors: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  Captured %d distinct modem scan cycle(s).\n", cycles)
	if len(neighbors4G) > 0 {
		fmt.Println("  Top 4G neighbors seen:")
		limit := len(neighbors4G)
		if limit > 8 {
			limit = 8
		}
		for _, n := range neighbors4G[:limit] {
			bTxt := "?"
			if e, err := strconv.Atoi(n.EARFCN); err == nil {
				if b, ok := earfcnToBand(e); ok {
					bTxt = fmt.Sprintf("B%d", b)
				}
			}
			fmt.Printf("    EARFCN %s (%s) / PCI %s | RSRP %.0f | RSRQ %.0f | SINR %.0f | seen %dx\n",
				n.EARFCN, bTxt, n.PCI, n.MaxRSRP, n.MaxRSRQ, n.MaxSINR, n.Count)
		}
	} else {
		fmt.Println("  No 4G neighbor cells reported.")
	}
	fmt.Printf("  5G neighbors reported: %d\n", len(neighbors5G))

	modeChoice := strings.ToLower(prompt(reader, "\nScan mode — [Q]uick (detected bands) or [F]ull (all router-supported bands)", "Q"))
	fullScan := modeChoice == "f"
	includeCell := strings.ToLower(prompt(reader, "Include Cell Lock tests on top 3 neighbors? [Y/n]", "Y")) != "n"
	researchTimes := 2
	if s := prompt(reader, "Re-searches per config (2 recommended for carrier aggregation)", "2"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 5 {
			researchTimes = n
		}
	}

	cands := buildCandidates(base, neighbors4G, neighbors5G, includeCell, fullScan)
	fmt.Printf("\nTesting %d configurations (%d re-search each)...\n\n", len(cands), researchTimes)

	results := make([]TestResult, 0, len(cands))
	for idx, cfg := range cands {
		fmt.Printf("[%d/%d] Testing: %s ...\n", idx+1, len(cands), cfg.Label)
		runs, err := rc.ApplyConfig(cfg, researchTimes, 6500*time.Millisecond)
		if err != nil {
			fmt.Printf("       -> ERROR: %v\n", err)
			continue
		}
		score, hasSig, avgRSRP, avgRSRQ, avgSINR, avgCQI, bestBW, consistent := scoreRuns(runs)
		last := runs[len(runs)-1]
		res := TestResult{
			Config:     cfg,
			Runs:       runs,
			Score:      score,
			HasSignal:  hasSig,
			AvgRSRP:    avgRSRP,
			AvgRSRQ:    avgRSRQ,
			AvgSINR:    avgSINR,
			AvgCQI:     avgCQI,
			BestBW:     bestBW,
			BandsSeen:  last.Band,
			PCISeen:    last.PCI,
			ENodeBSeen: last.ENodeB,
			Consistent: consistent,
		}
		results = append(results, res)
		fmt.Printf("       -> Band %s (%dM) | RSRP %s | RSRQ %s | SINR %s | CQI %s | Score %.1f\n",
			res.BandsSeen, int(res.BestBW),
			fmtOpt(res.AvgRSRP, hasSig), fmtOpt(res.AvgRSRQ, hasSig),
			fmtOpt(res.AvgSINR, hasSig), fmtOpt(res.AvgCQI, hasSig),
			res.Score)
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	printResultsTable(results, 0)
	interactiveMenu(reader, rc, results, base)
}
