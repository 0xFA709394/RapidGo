package httpx

import (
	"encoding/csv"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCSVResponse(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx := newCtx(recorder, httptest.NewRequest(http.MethodGet, "/export", nil))
	err := ctx.CSV(CSVOptions{Filename: "订单 报表.csv"}, func(writer *CSVWriter) error {
		return writer.WriteAll([][]string{
			{"订单号", "金额", "备注"},
			{"42", "=1+2", "多行\n内容"},
			{"43", "-10", "@mention"},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if recorder.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
		!strings.Contains(recorder.Header().Get("Content-Disposition"), "filename*=") ||
		recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("CSV headers = %#v", recorder.Header())
	}
	body := strings.TrimPrefix(recorder.Body.String(), "\xEF\xBB\xBF")
	records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 || records[1][1] != "'=1+2" || records[1][2] != "多行\n内容" || records[2][1] != "'-10" || records[2][2] != "'@mention" {
		t.Fatalf("CSV records = %#v", records)
	}
}

func TestCSVAllowsFormulasAndSkipsBOM(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx := newCtx(recorder, httptest.NewRequest(http.MethodGet, "/export", nil))
	err := ctx.CSV(CSVOptions{Filename: "data.csv", SkipBOM: true, AllowFormulas: true}, func(writer *CSVWriter) error {
		return writer.Write([]string{"=1+2"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(recorder.Body.String(), "\xEF\xBB\xBF") || recorder.Body.String() != "=1+2\n" {
		t.Fatalf("CSV body = %q", recorder.Body.String())
	}
}

func TestCSVValidatesFilenameAndCallback(t *testing.T) {
	for _, filename := range []string{"", "bad\r\nname.csv", "path/file.csv", `bad\file.csv`} {
		ctx := newCtx(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/export", nil))
		if err := ctx.CSV(CSVOptions{Filename: filename}, func(*CSVWriter) error { return nil }); err == nil {
			t.Fatalf("filename %q should be rejected", filename)
		}
	}
	ctx := newCtx(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/export", nil))
	if err := ctx.CSV(CSVOptions{Filename: "data.csv"}, nil); err == nil {
		t.Fatal("expected nil callback error")
	}
}

func TestCSVPropagatesCallbackError(t *testing.T) {
	expected := errors.New("query failed")
	ctx := newCtx(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/export", nil))
	err := ctx.CSV(CSVOptions{Filename: "data.csv"}, func(*CSVWriter) error { return expected })
	if !errors.Is(err, expected) {
		t.Fatalf("CSV error = %v", err)
	}
}
