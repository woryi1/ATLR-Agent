package server

// Weather for the dynamic capsule.
//
// The location belongs to the user, not to the WebView2 cache: it is stored in
// the personal-data area (Data/User/weather.json, next to config.yml and the
// identity files) so it survives a cache wipe and travels with a portable copy.
// The weather itself is cached only in memory for a few minutes — the location
// is the thing worth keeping, not today's temperature.
//
// Sources:
//   - ip-api.com for a first-run city + coordinates (no key, Chinese names).
//   - open-meteo.com for the forecast (no key; coordinates keep it accurate
//     even when the browser grants a GPS fix).
//
// All calls are server-side: the page talks to /api/weather so the browser's
// CORS rules and the Chinese network environment don't decide whether the
// capsule can show a temperature.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-octo/octo-agent/internal/datahome"
)

// weatherLocation is the persisted personal setting. Coordinates are what the
// forecast needs; city is only a label.
type weatherLocation struct {
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	City      string  `json:"city,omitempty"`
	UpdatedAt string  `json:"updated_at,omitempty"`
}

// weatherNow is what the capsule renders.
type weatherNow struct {
	OK        bool    `json:"ok"`
	City      string  `json:"city,omitempty"`
	Text      string  `json:"text,omitempty"`
	Temp      float64 `json:"temp"`
	TempMax   float64 `json:"temp_max"`
	TempMin   float64 `json:"temp_min"`
	WindKMH   float64 `json:"wind_kmh"`
	Humidity  int     `json:"humidity"`
	Code      int     `json:"code"`
	UpdatedAt string  `json:"updated_at,omitempty"`
	Source    string  `json:"source,omitempty"`
	// NeedLocation is set when there is neither a saved location nor a usable
	// IP fix, so the page can ask the browser for one.
	NeedLocation bool   `json:"need_location,omitempty"`
	Error        string `json:"error,omitempty"`
}

type weatherLocationRequest struct {
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	City string  `json:"city"`
}

const weatherFile = "weather.json"

var (
	weatherMu    sync.Mutex
	weatherCache struct {
		key string
		at  time.Time
		val weatherNow
	}
)

func weatherPath() (string, error) {
	return datahome.RegionPath(datahome.RegionUser, weatherFile)
}

func loadWeatherLocation() (weatherLocation, error) {
	path, err := weatherPath()
	if err != nil {
		return weatherLocation{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return weatherLocation{}, nil
		}
		return weatherLocation{}, err
	}
	var loc weatherLocation
	if err := json.Unmarshal(data, &loc); err != nil {
		return weatherLocation{}, nil // a corrupt file is recreated on the next fix
	}
	return loc, nil
}

func saveWeatherLocation(loc weatherLocation) error {
	path, err := weatherPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	loc.UpdatedAt = time.Now().Format(time.RFC3339)
	data, err := json.MarshalIndent(loc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// ipLocate asks ip-api for the machine's public location. It is the fallback
// when the browser refuses geolocation (WebView2 permission prompts are not
// wired by the shell) and the first-run seed. Chinese city names come back
// directly, which is what the capsule shows.
func ipLocate(ctx context.Context) (weatherLocation, error) {
	// A Chinese IP database first: it is the only free source that returns the
	// county (区/县), which is what the capsule should name. ip-api only knows the
	// city, so on a provincial connection it reads "郑州市" for someone in 襄城县.
	if loc, err := chinaIPLocate(ctx); err == nil {
		return loc, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://ip-api.com/json/?lang=zh-CN&fields=status,city,regionName,lat,lon", nil)
	if err != nil {
		return weatherLocation{}, err
	}
	res, err := weatherHTTP.Do(req)
	if err != nil {
		return weatherLocation{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return weatherLocation{}, fmt.Errorf("ip locate: status %d", res.StatusCode)
	}
	var body struct {
		Status string  `json:"status"`
		City   string  `json:"city"`
		Lat    float64 `json:"lat"`
		Lon    float64 `json:"lon"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body); err != nil {
		return weatherLocation{}, err
	}
	if body.Status != "success" || (body.Lat == 0 && body.Lon == 0) {
		return weatherLocation{}, fmt.Errorf("ip locate: %s", body.Status)
	}
	return weatherLocation{Lat: body.Lat, Lon: body.Lon, City: body.City}, nil
}

var weatherHTTP = &http.Client{Timeout: 8 * time.Second}

// chinaIPLocate resolves the county (区/县) from a free Chinese IP database and
// turns that name into coordinates through Open-Meteo's geocoder. Both calls are
// keyless; the pair is what makes "河南省许昌市襄城县" possible when the shell
// cannot grant a GPS fix.
func chinaIPLocate(ctx context.Context) (weatherLocation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.vore.top/api/IPdata", nil)
	if err != nil {
		return weatherLocation{}, err
	}
	res, err := weatherHTTP.Do(req)
	if err != nil {
		return weatherLocation{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return weatherLocation{}, fmt.Errorf("ip locate: status %d", res.StatusCode)
	}
	var body struct {
		Code   int `json:"code"`
		IPData struct {
			Info1 string `json:"info1"` // 省
			Info2 string `json:"info2"` // 市
			Info3 string `json:"info3"` // 区/县
		} `json:"ipdata"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body); err != nil {
		return weatherLocation{}, err
	}
	info2 := strings.TrimSpace(body.IPData.Info2)
	info3 := strings.TrimSpace(body.IPData.Info3)
	label := info2 + info3
	if info3 == "" {
		label = info2
	}
	if label == "" {
		return weatherLocation{}, fmt.Errorf("ip locate: empty region")
	}
	lat, lon, ok := geocodeCN(ctx, info3)
	if !ok {
		lat, lon, ok = geocodeCN(ctx, info2)
	}
	if !ok {
		return weatherLocation{}, fmt.Errorf("ip locate: cannot geocode %q", label)
	}
	return weatherLocation{Lat: lat, Lon: lon, City: label}, nil
}

// geocodeCN resolves a Chinese place name to coordinates. The published names
// carry an administrative suffix ("襄城县") that the geocoder does not know, so
// the bare name is tried as well.
func geocodeCN(ctx context.Context, name string) (float64, float64, bool) {
	for _, candidate := range []string{strings.TrimSpace(name), stripAdminSuffix(name)} {
		if candidate == "" {
			continue
		}
		endpoint := "https://geocoding-api.open-meteo.com/v1/search?count=1&language=zh&format=json&name=" + url.QueryEscape(candidate)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			continue
		}
		res, err := weatherHTTP.Do(req)
		if err != nil {
			continue
		}
		var body struct {
			Results []struct {
				Latitude  float64 `json:"latitude"`
				Longitude float64 `json:"longitude"`
			} `json:"results"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&body)
		res.Body.Close()
		if decodeErr != nil || len(body.Results) == 0 {
			continue
		}
		if validCoords(body.Results[0].Latitude, body.Results[0].Longitude) {
			return body.Results[0].Latitude, body.Results[0].Longitude, true
		}
	}
	return 0, 0, false
}

// stripAdminSuffix drops the trailing 省/市/县/区 so "襄城县" becomes "襄城".
func stripAdminSuffix(name string) string {
	name = strings.TrimSpace(name)
	for _, suffix := range []string{"自治县", "自治州", "自治旗", "县", "区", "市", "旗", "盟", "镇"} {
		if strings.HasSuffix(name, suffix) && len([]rune(name)) > len([]rune(suffix)) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return ""
}

// hasCounty reports whether a saved label is already county-level. Older
// records came from ip-api, which only knows the city ("郑州市"), so those are
// worth re-resolving once — otherwise a user in 襄城县 keeps seeing the
// provincial capital's weather.
func hasCounty(city string) bool {
	for _, suffix := range []string{"县", "区", "旗"} {
		if strings.Contains(city, suffix) {
			return true
		}
	}
	return false
}

// resolveWeatherLocation returns the saved location, seeding it from IP when
// there is none. A saved location always wins: the IP fix is a guess, while the
// user's own GPS fix is not.
func resolveWeatherLocation(ctx context.Context) (weatherLocation, error) {
	loc, err := loadWeatherLocation()
	if err != nil {
		return weatherLocation{}, err
	}
	if loc.Lat != 0 || loc.Lon != 0 {
		// A GPS fix has no place name of its own; fill the label from the county
		// database once instead of leaving the capsule city-less.
		if loc.City == "" {
			if c, err := chinaIPLocate(ctx); err == nil && c.City != "" {
				loc.City = c.City
				_ = saveWeatherLocation(loc)
			}
			return loc, nil
		}
		// A city-only label is a record from the old city-level locator. Resolve
		// it again with coordinates, so the temperature belongs to the county and
		// not to a city a hundred kilometres away.
		if !hasCounty(loc.City) {
			if fresh, err := chinaIPLocate(ctx); err == nil {
				_ = saveWeatherLocation(fresh)
				return fresh, nil
			}
		}
		return loc, nil
	}
	loc, err = ipLocate(ctx)
	if err != nil {
		return weatherLocation{}, err
	}
	_ = saveWeatherLocation(loc)
	return loc, nil
}

func validCoords(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.IsInf(lat, 0) || math.IsInf(lon, 0) {
		return false
	}
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && !(lat == 0 && lon == 0)
}

// fetchOpenMeteo asks open-meteo for the current conditions plus today's range.
func fetchOpenMeteo(ctx context.Context, loc weatherLocation) (weatherNow, error) {
	q := url.Values{}
	q.Set("latitude", strconv.FormatFloat(loc.Lat, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(loc.Lon, 'f', 4, 64))
	q.Set("current", "temperature_2m,weather_code,wind_speed_10m,relative_humidity_2m")
	q.Set("daily", "weather_code,temperature_2m_max,temperature_2m_min")
	q.Set("timezone", "Asia/Shanghai")
	q.Set("forecast_days", "1")
	endpoint := "https://api.open-meteo.com/v1/forecast?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return weatherNow{}, err
	}
	res, err := weatherHTTP.Do(req)
	if err != nil {
		return weatherNow{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return weatherNow{}, fmt.Errorf("open-meteo: status %d", res.StatusCode)
	}
	var body struct {
		Current struct {
			Temp     float64 `json:"temperature_2m"`
			Code     int     `json:"weather_code"`
			Wind     float64 `json:"wind_speed_10m"`
			Humidity int     `json:"relative_humidity_2m"`
		} `json:"current"`
		Daily struct {
			Code []int     `json:"weather_code"`
			Max  []float64 `json:"temperature_2m_max"`
			Min  []float64 `json:"temperature_2m_min"`
		} `json:"daily"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&body); err != nil {
		return weatherNow{}, err
	}
	out := weatherNow{
		OK:        true,
		City:      loc.City,
		Temp:      body.Current.Temp,
		Code:      body.Current.Code,
		WindKMH:   body.Current.Wind,
		Humidity:  body.Current.Humidity,
		Text:      weatherText(body.Current.Code),
		UpdatedAt: time.Now().Format(time.RFC3339),
		Source:    "open-meteo",
	}
	if len(body.Daily.Max) > 0 {
		out.TempMax = body.Daily.Max[0]
	}
	if len(body.Daily.Min) > 0 {
		out.TempMin = body.Daily.Min[0]
	}
	if len(body.Daily.Code) > 0 {
		// Today's dominant condition reads better than the instantaneous code
		// (a passing shower would otherwise label the whole day as rain).
		out.Text = weatherText(body.Daily.Code[0])
	}
	return out, nil
}

// weatherText maps a WMO weather code to the Chinese label the capsule shows.
func weatherText(code int) string {
	switch code {
	case 0:
		return "晴"
	case 1:
		return "大部晴"
	case 2:
		return "多云"
	case 3:
		return "阴"
	case 45, 48:
		return "雾"
	case 51, 53, 55:
		return "毛毛雨"
	case 56, 57:
		return "冻雨"
	case 61:
		return "小雨"
	case 63:
		return "中雨"
	case 65:
		return "大雨"
	case 66, 67:
		return "冻雨"
	case 71:
		return "小雪"
	case 73:
		return "中雪"
	case 75:
		return "大雪"
	case 77:
		return "雪粒"
	case 80:
		return "阵雨"
	case 81:
		return "强阵雨"
	case 82:
		return "暴雨"
	case 85:
		return "阵雪"
	case 86:
		return "强阵雪"
	case 95:
		return "雷阵雨"
	case 96, 99:
		return "雷暴冰雹"
	default:
		return "未知"
	}
}

// GET /api/weather — today's weather for the saved (or IP-derived) location.
// Registered for both `octo serve` and the desktop shell; it is a plain
// loopback HTTP endpoint with no native dependency.
func (s *Server) handleGetWeather(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	loc, err := resolveWeatherLocation(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, weatherNow{OK: false, NeedLocation: true,
			Error: "无法确定当前位置", UpdatedAt: time.Now().Format(time.RFC3339)})
		return
	}

	key := fmt.Sprintf("%.2f,%.2f", loc.Lat, loc.Lon)
	weatherMu.Lock()
	if weatherCache.key == key && time.Since(weatherCache.at) < 10*time.Minute {
		cached := weatherCache.val
		weatherMu.Unlock()
		cached.City = loc.City
		writeJSON(w, http.StatusOK, cached)
		return
	}
	weatherMu.Unlock()

	out, err := fetchOpenMeteo(ctx, loc)
	if err != nil {
		writeJSON(w, http.StatusOK, weatherNow{OK: false, City: loc.City,
			Error: "天气服务暂不可用", UpdatedAt: time.Now().Format(time.RFC3339)})
		return
	}
	weatherMu.Lock()
	weatherCache.key, weatherCache.at, weatherCache.val = key, time.Now(), out
	weatherMu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

// POST /api/weather/location — store a browser/GPS fix in the personal-data
// folder. The city label is kept from the previous record when the page only
// has coordinates, so a GPS fix doesn't blank the capsule's city name.
func (s *Server) handleSetWeatherLocation(w http.ResponseWriter, r *http.Request) {
	var req weatherLocationRequest
	if err := readBodyJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if !validCoords(req.Lat, req.Lon) {
		writeError(w, http.StatusBadRequest, "invalid coordinates")
		return
	}
	loc := weatherLocation{Lat: req.Lat, Lon: req.Lon, City: strings.TrimSpace(req.City)}
	if loc.City == "" {
		if prev, err := loadWeatherLocation(); err == nil && prev.City != "" {
			loc.City = prev.City
		}
	}
	if loc.City == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		if ip, err := ipLocate(ctx); err == nil {
			loc.City = ip.City
		}
		cancel()
	}
	if err := saveWeatherLocation(loc); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	weatherMu.Lock()
	weatherCache = struct {
		key string
		at  time.Time
		val weatherNow
	}{}
	weatherMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "city": loc.City, "lat": loc.Lat, "lon": loc.Lon})
}
