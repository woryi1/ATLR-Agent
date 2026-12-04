package server

import "testing"

func TestWeatherText(t *testing.T) {
	cases := map[int]string{
		0:  "晴",
		3:  "阴",
		45: "雾",
		61: "小雨",
		73: "中雪",
		95: "雷阵雨",
		99: "雷暴冰雹",
		-1: "未知",
	}
	for code, want := range cases {
		if got := weatherText(code); got != want {
			t.Errorf("weatherText(%d) = %q, want %q", code, got, want)
		}
	}
}

func TestValidCoords(t *testing.T) {
	ok := [][2]float64{{34.7, 113.6}, {-33.9, 151.2}, {0.1, 0.1}}
	for _, c := range ok {
		if !validCoords(c[0], c[1]) {
			t.Errorf("validCoords(%v, %v) = false, want true", c[0], c[1])
		}
	}
	bad := [][2]float64{{0, 0}, {91, 10}, {-91, 10}, {10, 181}, {10, -181}}
	for _, c := range bad {
		if validCoords(c[0], c[1]) {
			t.Errorf("validCoords(%v, %v) = true, want false", c[0], c[1])
		}
	}
}
