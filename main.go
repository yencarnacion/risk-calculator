package main

import (
	"bytes"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	configPathFlag = flag.String("config", "config.yaml", "path to app config YAML")
	portFlag       = flag.Int("port", 0, "HTTP port (overrides PORT and config)")
	dataDirFlag    = flag.String("data", "", "directory for settings and CSV logs (overrides config)")
)

//go:embed web/*
var webFiles embed.FS

var eastern = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		return time.Local
	}
	return loc
}()

type server struct {
	dataDir         string
	settingsPath    string
	defaultSettings settings
	mu              sync.Mutex
}

type settings struct {
	DailyStop    float64            `json:"dailyStop"`
	RiskPercents map[string]float64 `json:"riskPercents"`
	UpdatedAt    string             `json:"updatedAt,omitempty"`
}

type appConfig struct {
	Server   serverConfig
	Defaults defaultConfig
	Formulas formulaConfig
}

type serverConfig struct {
	Port    int
	DataDir string
}

type defaultConfig struct {
	DailyStop float64
}

type formulaConfig struct {
	RiskPercents map[string]float64
}

type tradeRecord struct {
	ClientID         string  `json:"clientId"`
	TradeDate        string  `json:"tradeDate"`
	GradedAt         string  `json:"gradedAt"`
	EntryTime        string  `json:"entryTime"`
	ServerReceivedAt string  `json:"serverReceivedAt,omitempty"`
	SyncedAt         string  `json:"syncedAt,omitempty"`
	Ticker           string  `json:"ticker"`
	Grade            string  `json:"grade"`
	Direction        string  `json:"direction"`
	Price            float64 `json:"price"`
	Stop             float64 `json:"stop"`
	StopDistance     float64 `json:"stopDistance"`
	RiskPercent      float64 `json:"riskPercent"`
	DailyStop        float64 `json:"dailyStop"`
	RiskAmount       float64 `json:"riskAmount"`
	Shares           int     `json:"shares"`
	PositionValue    float64 `json:"positionValue"`
	ExitPrice        float64 `json:"exitPrice,omitempty"`
	ExitTime         string  `json:"exitTime,omitempty"`
	Status           string  `json:"status"`
	Notes            string  `json:"notes,omitempty"`
}

type syncRequest struct {
	Trades []tradeRecord `json:"trades"`
}

type syncResponse struct {
	OK     bool          `json:"ok"`
	Saved  int           `json:"saved"`
	Trades []tradeRecord `json:"trades"`
}

var csvHeader = []string{
	"client_id",
	"trade_date",
	"graded_at",
	"entry_time",
	"server_received_at",
	"synced_at",
	"ticker",
	"grade",
	"direction",
	"price",
	"stop",
	"stop_distance",
	"risk_percent",
	"daily_stop",
	"risk_amount",
	"shares",
	"position_value",
	"exit_price",
	"exit_time",
	"status",
	"notes",
}

func defaultAppConfig() appConfig {
	return appConfig{
		Server: serverConfig{
			Port:    9092,
			DataDir: "data",
		},
		Defaults: defaultConfig{
			DailyStop: 3000,
		},
		Formulas: formulaConfig{
			RiskPercents: map[string]float64{
				"A+": 0.80,
				"A":  0.30,
				"B":  0.15,
				"C":  0.05,
			},
		},
	}
}

func settingsFromConfig(cfg appConfig) settings {
	return settings{
		DailyStop:    cfg.Defaults.DailyStop,
		RiskPercents: copyRiskPercents(cfg.Formulas.RiskPercents),
	}
}

func copyRiskPercents(in map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func loadAppConfig(path string) (appConfig, error) {
	cfg := defaultAppConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, writeDefaultAppConfig(path, cfg)
		}
		return cfg, err
	}
	if err := parseAppConfigYAML(string(b), &cfg); err != nil {
		return cfg, err
	}
	return normalizeAppConfig(cfg), nil
}

func normalizeAppConfig(cfg appConfig) appConfig {
	defaults := defaultAppConfig()
	if cfg.Server.Port <= 0 {
		cfg.Server.Port = defaults.Server.Port
	}
	cfg.Server.DataDir = strings.TrimSpace(cfg.Server.DataDir)
	if cfg.Server.DataDir == "" {
		cfg.Server.DataDir = defaults.Server.DataDir
	}
	if cfg.Defaults.DailyStop <= 0 || math.IsNaN(cfg.Defaults.DailyStop) || math.IsInf(cfg.Defaults.DailyStop, 0) {
		cfg.Defaults.DailyStop = defaults.Defaults.DailyStop
	}
	if cfg.Formulas.RiskPercents == nil {
		cfg.Formulas.RiskPercents = map[string]float64{}
	}
	for grade, value := range defaults.Formulas.RiskPercents {
		if cfg.Formulas.RiskPercents[grade] <= 0 {
			cfg.Formulas.RiskPercents[grade] = value
		}
	}
	return cfg
}

func writeDefaultAppConfig(path string, cfg appConfig) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, []byte(formatAppConfigYAML(cfg)), 0o644)
}

func formatAppConfigYAML(cfg appConfig) string {
	return fmt.Sprintf(`server:
  port: %d
  data_dir: %s

defaults:
  daily_stop: %s

formulas:
  risk_percents:
    "A+": %s
    A: %s
    B: %s
    C: %s
`,
		cfg.Server.Port,
		cfg.Server.DataDir,
		formatFloat(cfg.Defaults.DailyStop, 2),
		formatFloat(cfg.Formulas.RiskPercents["A+"], 4),
		formatFloat(cfg.Formulas.RiskPercents["A"], 4),
		formatFloat(cfg.Formulas.RiskPercents["B"], 4),
		formatFloat(cfg.Formulas.RiskPercents["C"], 4),
	)
}

func parseAppConfigYAML(src string, cfg *appConfig) error {
	section := ""
	subsection := ""
	for lineNo, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(stripYAMLComment(raw))
		if line == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if indent == 0 {
			key, value, ok := splitYAMLKeyValue(line)
			if !ok {
				return fmt.Errorf("config.yaml line %d: expected key", lineNo+1)
			}
			section = normalizeYAMLKey(key)
			subsection = ""
			if value != "" {
				return fmt.Errorf("config.yaml line %d: section %q must not have a value", lineNo+1, key)
			}
			continue
		}
		rawKey, value, ok := splitYAMLKeyValue(line)
		if !ok {
			return fmt.Errorf("config.yaml line %d: expected key/value", lineNo+1)
		}
		key := normalizeYAMLKey(rawKey)
		if value == "" {
			subsection = key
			continue
		}
		switch {
		case section == "server" && key == "port":
			port, err := strconv.Atoi(value)
			if err != nil || port <= 0 {
				return fmt.Errorf("config.yaml line %d: port must be a positive integer", lineNo+1)
			}
			cfg.Server.Port = port
		case section == "server" && key == "data_dir":
			cfg.Server.DataDir = unquoteYAMLValue(value)
		case section == "defaults" && key == "daily_stop":
			dailyStop, err := strconv.ParseFloat(value, 64)
			if err != nil || dailyStop <= 0 {
				return fmt.Errorf("config.yaml line %d: daily_stop must be a positive number", lineNo+1)
			}
			cfg.Defaults.DailyStop = dailyStop
		case section == "formulas" && subsection == "risk_percents":
			riskPercent, err := strconv.ParseFloat(value, 64)
			if err != nil || riskPercent <= 0 || riskPercent > 1 {
				return fmt.Errorf("config.yaml line %d: risk percent must be between 0 and 1", lineNo+1)
			}
			if cfg.Formulas.RiskPercents == nil {
				cfg.Formulas.RiskPercents = map[string]float64{}
			}
			cfg.Formulas.RiskPercents[normalizeGradeKey(rawKey)] = riskPercent
		}
	}
	return nil
}

func normalizeGradeKey(key string) string {
	key = strings.ToUpper(unquoteYAMLValue(strings.TrimSpace(key)))
	if key == "APLUS" || key == "A PLUS" {
		return "A+"
	}
	return key
}

func stripYAMLComment(line string) string {
	inSingle := false
	inDouble := false
	for i, r := range line {
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}
	return line
}

func splitYAMLKeyValue(line string) (string, string, bool) {
	parts := strings.SplitN(line, ":", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	key := strings.TrimSpace(parts[0])
	value := strings.TrimSpace(parts[1])
	return key, value, key != ""
}

func normalizeYAMLKey(key string) string {
	return strings.ToLower(unquoteYAMLValue(strings.TrimSpace(key)))
}

func unquoteYAMLValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

func main() {
	flag.Parse()
	cfg, err := loadAppConfig(*configPathFlag)
	if err != nil {
		log.Fatal(err)
	}
	defaultSettings, err := normalizeSettings(settingsFromConfig(cfg), settingsFromConfig(defaultAppConfig()))
	if err != nil {
		log.Fatal(err)
	}

	port := cfg.Server.Port
	if envPort := strings.TrimSpace(os.Getenv("PORT")); envPort != "" {
		if parsed, err := strconv.Atoi(envPort); err == nil && parsed > 0 {
			port = parsed
		}
	}
	if *portFlag > 0 {
		port = *portFlag
	}
	dataDir := cfg.Server.DataDir
	if strings.TrimSpace(*dataDirFlag) != "" {
		dataDir = strings.TrimSpace(*dataDirFlag)
	}

	s := &server{
		dataDir:         dataDir,
		settingsPath:    filepath.Join(dataDir, "settings.json"),
		defaultSettings: defaultSettings,
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "trades"), 0o755); err != nil {
		log.Fatal(err)
	}
	if _, err := s.loadSettings(); err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.healthHandler)
	mux.HandleFunc("/api/settings", s.settingsHandler)
	mux.HandleFunc("/api/trades", s.tradesHandler)
	mux.HandleFunc("/api/trades/sync", s.syncHandler)
	mux.HandleFunc("/", s.webHandler)

	addr := fmt.Sprintf(":%d", port)
	log.Printf("Serving on http://localhost%s", addr)
	log.Fatal(http.ListenAndServe(addr, logRequests(mux)))
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func (s *server) healthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "time": time.Now().In(eastern).Format(time.RFC3339)})
}

func (s *server) webHandler(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	path = filepath.Clean(path)
	if strings.HasPrefix(path, "..") {
		http.NotFound(w, r)
		return
	}
	if path == "defaults.js" {
		s.defaultsJSHandler(w, r)
		return
	}
	if path == "sw.js" {
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Header().Set("Cache-Control", "no-cache")
	}
	if path == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := fs.Stat(sub, path); err != nil {
		if strings.Contains(r.Header.Get("Accept"), "text/html") {
			path = "index.html"
		} else {
			http.NotFound(w, r)
			return
		}
	}
	b, err := fs.ReadFile(sub, path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(b))
}

func (s *server) defaultsJSHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	b, err := json.Marshal(s.defaultSettings)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte("window.RISK_CALCULATOR_DEFAULT_SETTINGS = "))
	_, _ = w.Write(b)
	_, _ = w.Write([]byte(";\n"))
}

func (s *server) settingsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.loadSettings()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, cfg)
	case http.MethodPost:
		var incoming settings
		if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
			http.Error(w, "invalid settings JSON", http.StatusBadRequest)
			return
		}
		normalized, err := s.normalizeSettings(incoming)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.saveSettings(normalized); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, normalized)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *server) tradesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	date := strings.TrimSpace(r.URL.Query().Get("date"))
	if date == "" {
		date = time.Now().In(eastern).Format("2006-01-02")
	}
	if !validDate(date) {
		http.Error(w, "date must be YYYY-MM-DD", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	records, err := s.readDay(date)
	s.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"date": date, "trades": records})
}

func (s *server) syncHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req syncRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid sync JSON", http.StatusBadRequest)
		return
	}
	if len(req.Trades) == 0 {
		writeJSON(w, http.StatusOK, syncResponse{OK: true})
		return
	}

	now := time.Now().In(eastern).Format(time.RFC3339)
	grouped := map[string][]tradeRecord{}
	saved := make([]tradeRecord, 0, len(req.Trades))
	for _, rec := range req.Trades {
		normalized, err := normalizeTrade(rec)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		normalized.SyncedAt = now
		grouped[normalized.TradeDate] = append(grouped[normalized.TradeDate], normalized)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for date, records := range grouped {
		current, err := s.readDay(date)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		byID := map[string]int{}
		for i, rec := range current {
			byID[rec.ClientID] = i
		}
		for _, rec := range records {
			if idx, exists := byID[rec.ClientID]; exists {
				if current[idx].ServerReceivedAt == "" {
					current[idx].ServerReceivedAt = now
				}
				rec.ServerReceivedAt = current[idx].ServerReceivedAt
				current[idx] = mergeTrade(current[idx], rec)
			} else {
				rec.ServerReceivedAt = now
				current = append(current, rec)
				byID[rec.ClientID] = len(current) - 1
			}
			saved = append(saved, rec)
		}
		sort.SliceStable(current, func(i, j int) bool {
			return current[i].EntryTime < current[j].EntryTime
		})
		if err := s.writeDay(date, current); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusOK, syncResponse{OK: true, Saved: len(saved), Trades: saved})
}

func mergeTrade(existing, incoming tradeRecord) tradeRecord {
	if incoming.ServerReceivedAt == "" {
		incoming.ServerReceivedAt = existing.ServerReceivedAt
	}
	if incoming.ExitTime == "" {
		incoming.ExitTime = existing.ExitTime
	}
	if incoming.ExitPrice == 0 {
		incoming.ExitPrice = existing.ExitPrice
	}
	if incoming.Status == "" {
		incoming.Status = existing.Status
	}
	return incoming
}

func (s *server) loadSettings() (settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSettingsUnlocked()
}

func (s *server) loadSettingsUnlocked() (settings, error) {
	cfg := s.defaultSettings
	b, err := os.ReadFile(s.settingsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg.UpdatedAt = time.Now().In(eastern).Format(time.RFC3339)
			return cfg, s.saveSettingsUnlocked(cfg)
		}
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	return s.normalizeSettings(cfg)
}

func (s *server) saveSettings(cfg settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveSettingsUnlocked(cfg)
}

func (s *server) saveSettingsUnlocked(cfg settings) error {
	normalized, err := s.normalizeSettings(cfg)
	if err != nil {
		return err
	}
	normalized.UpdatedAt = time.Now().In(eastern).Format(time.RFC3339)
	if err := os.MkdirAll(filepath.Dir(s.settingsPath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.settingsPath, append(b, '\n'), 0o644)
}

func (s *server) normalizeSettings(cfg settings) (settings, error) {
	return normalizeSettings(cfg, s.defaultSettings)
}

func normalizeSettings(cfg settings, defaults settings) (settings, error) {
	if cfg.DailyStop <= 0 || math.IsNaN(cfg.DailyStop) || math.IsInf(cfg.DailyStop, 0) {
		cfg.DailyStop = defaults.DailyStop
	}
	if cfg.RiskPercents == nil {
		cfg.RiskPercents = map[string]float64{}
	}
	for _, grade := range []string{"A+", "A", "B", "C"} {
		v := cfg.RiskPercents[grade]
		if v <= 0 || v > 1 || math.IsNaN(v) || math.IsInf(v, 0) {
			v = defaults.RiskPercents[grade]
		}
		cfg.RiskPercents[grade] = round(v, 4)
	}
	return cfg, nil
}

func normalizeTrade(rec tradeRecord) (tradeRecord, error) {
	rec.ClientID = strings.TrimSpace(rec.ClientID)
	if rec.ClientID == "" {
		return rec, errors.New("clientId is required")
	}
	rec.TradeDate = strings.TrimSpace(rec.TradeDate)
	if rec.TradeDate == "" {
		rec.TradeDate = dateFromTime(rec.EntryTime)
	}
	if !validDate(rec.TradeDate) {
		return rec, errors.New("tradeDate must be YYYY-MM-DD")
	}
	rec.Ticker = cleanTicker(rec.Ticker)
	rec.Grade = strings.ToUpper(strings.TrimSpace(rec.Grade))
	if rec.Grade == "APLUS" || rec.Grade == "A PLUS" {
		rec.Grade = "A+"
	}
	if !validGrade(rec.Grade) {
		return rec, errors.New("grade must be A+, A, B, or C")
	}
	rec.Direction = strings.ToLower(strings.TrimSpace(rec.Direction))
	if rec.Direction != "long" && rec.Direction != "short" {
		return rec, errors.New("direction must be long or short")
	}
	if rec.Price <= 0 || rec.Stop <= 0 {
		return rec, errors.New("price and stop must be greater than zero")
	}
	rec.StopDistance = round(math.Abs(rec.Price-rec.Stop), 4)
	if rec.StopDistance <= 0 {
		return rec, errors.New("price and stop cannot be equal")
	}
	rec.Price = round(rec.Price, 4)
	rec.Stop = round(rec.Stop, 4)
	rec.RiskPercent = round(rec.RiskPercent, 4)
	rec.DailyStop = round(rec.DailyStop, 2)
	rec.RiskAmount = round(rec.RiskAmount, 2)
	rec.PositionValue = round(rec.PositionValue, 2)
	rec.ExitPrice = round(rec.ExitPrice, 4)
	if rec.Status == "" {
		rec.Status = "open"
	}
	rec.Status = strings.ToLower(strings.TrimSpace(rec.Status))
	rec.Notes = strings.ReplaceAll(strings.TrimSpace(rec.Notes), "\r\n", "\n")
	return rec, nil
}

func cleanTicker(v string) string {
	v = strings.ToUpper(strings.TrimSpace(v))
	re := regexp.MustCompile(`[^A-Z0-9.\-]`)
	return re.ReplaceAllString(v, "")
}

func validGrade(v string) bool {
	switch v {
	case "A+", "A", "B", "C":
		return true
	default:
		return false
	}
}

func dateFromTime(v string) string {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.In(eastern).Format("2006-01-02")
	}
	return time.Now().In(eastern).Format("2006-01-02")
}

func validDate(v string) bool {
	_, err := time.Parse("2006-01-02", v)
	return err == nil
}

func (s *server) dayPath(date string) string {
	return filepath.Join(s.dataDir, "trades", date+".csv")
}

func (s *server) readDay(date string) ([]tradeRecord, error) {
	path := s.dayPath(date)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []tradeRecord{}, nil
		}
		return nil, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) < 2 {
		return []tradeRecord{}, nil
	}
	index := map[string]int{}
	for i, h := range rows[0] {
		index[h] = i
	}
	out := make([]tradeRecord, 0, len(rows)-1)
	for _, row := range rows[1:] {
		out = append(out, recordFromCSV(row, index))
	}
	return out, nil
}

func (s *server) writeDay(date string, records []tradeRecord) error {
	path := s.dayPath(date)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	if err := w.Write(csvHeader); err != nil {
		f.Close()
		return err
	}
	for _, rec := range records {
		if err := w.Write(recordToCSV(rec)); err != nil {
			f.Close()
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func recordFromCSV(row []string, index map[string]int) tradeRecord {
	get := func(key string) string {
		i, ok := index[key]
		if !ok || i < 0 || i >= len(row) {
			return ""
		}
		return row[i]
	}
	return tradeRecord{
		ClientID:         get("client_id"),
		TradeDate:        get("trade_date"),
		GradedAt:         get("graded_at"),
		EntryTime:        get("entry_time"),
		ServerReceivedAt: get("server_received_at"),
		SyncedAt:         get("synced_at"),
		Ticker:           get("ticker"),
		Grade:            get("grade"),
		Direction:        get("direction"),
		Price:            parseFloat(get("price")),
		Stop:             parseFloat(get("stop")),
		StopDistance:     parseFloat(get("stop_distance")),
		RiskPercent:      parseFloat(get("risk_percent")),
		DailyStop:        parseFloat(get("daily_stop")),
		RiskAmount:       parseFloat(get("risk_amount")),
		Shares:           int(parseFloat(get("shares"))),
		PositionValue:    parseFloat(get("position_value")),
		ExitPrice:        parseFloat(get("exit_price")),
		ExitTime:         get("exit_time"),
		Status:           get("status"),
		Notes:            get("notes"),
	}
}

func recordToCSV(rec tradeRecord) []string {
	return []string{
		rec.ClientID,
		rec.TradeDate,
		rec.GradedAt,
		rec.EntryTime,
		rec.ServerReceivedAt,
		rec.SyncedAt,
		rec.Ticker,
		rec.Grade,
		rec.Direction,
		formatFloat(rec.Price, 4),
		formatFloat(rec.Stop, 4),
		formatFloat(rec.StopDistance, 4),
		formatFloat(rec.RiskPercent, 4),
		formatFloat(rec.DailyStop, 2),
		formatFloat(rec.RiskAmount, 2),
		strconv.Itoa(rec.Shares),
		formatFloat(rec.PositionValue, 2),
		optionalFloat(rec.ExitPrice, 4),
		rec.ExitTime,
		rec.Status,
		rec.Notes,
	}
}

func parseFloat(v string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
	return f
}

func formatFloat(v float64, places int) string {
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(round(v, places), 'f', places, 64)
}

func optionalFloat(v float64, places int) string {
	if v == 0 {
		return ""
	}
	return formatFloat(v, places)
}

func round(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
