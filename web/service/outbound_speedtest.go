package service

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
)

const (
	outboundSpeedTestDuration    = 5 * time.Second
	outboundSpeedTestDownloadURL = "https://speed.cloudflare.com/__down?bytes=50000000"
	outboundSpeedTestUploadURL   = "https://speed.cloudflare.com/__up"
)

var outboundSpeedTestMu sync.Mutex

type OutboundSpeedTestResult struct {
	Id       int     `json:"id"`
	Tag      string  `json:"tag"`
	Success  bool    `json:"success"`
	Download float64 `json:"download"`
	Upload   float64 `json:"upload"`
	Message  string  `json:"message"`
}

func (s *OutboundService) SpeedTestOutbound(id int) (*OutboundSpeedTestResult, error) {
	outbound, err := s.GetOutbound(id)
	if err != nil {
		return nil, err
	}
	if !outboundSpeedTestMu.TryLock() {
		return nil, common.NewError("已有出站测速正在进行，请稍后再试")
	}
	defer outboundSpeedTestMu.Unlock()
	return s.speedTestSingleOutbound(outbound), nil
}

func (s *OutboundService) speedTestSingleOutbound(outbound *model.Outbound) *OutboundSpeedTestResult {
	result := &OutboundSpeedTestResult{
		Id:  outbound.Id,
		Tag: outbound.Tag,
	}

	port, stop, err := startOutboundTestProxy(outbound)
	if err != nil {
		result.Message = err.Error()
		return result
	}
	defer stop()

	proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		result.Message = err.Error()
		return result
	}
	transport := &http.Transport{
		Proxy:               http.ProxyURL(proxyURL),
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
		ForceAttemptHTTP2:   true,
		DisableCompression:  true,
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	client := &http.Client{Transport: transport}
	defer transport.CloseIdleConnections()

	download, err := measureDownloadSpeed(client, outboundSpeedTestDownloadURL, outboundSpeedTestDuration)
	if err != nil {
		result.Message = "下载测速失败: " + err.Error()
		return result
	}
	result.Download = download

	upload, err := measureUploadSpeed(client, outboundSpeedTestUploadURL, outboundSpeedTestDuration)
	if err != nil {
		result.Message = "上传测速失败: " + err.Error()
		return result
	}
	result.Upload = upload
	result.Success = true
	logger.Debug("Outbound speed test succeeded:", outbound.Tag, download, upload)
	return result
}

func measureDownloadSpeed(client *http.Client, target string, duration time.Duration) (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()

	start := time.Now()
	var total int64
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return 0, err
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				break
			}
			return 0, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return 0, common.NewErrorf("unexpected status code: %d", resp.StatusCode)
		}
		n, readErr := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		total += n
		if ctx.Err() == context.DeadlineExceeded {
			break
		}
		if readErr != nil {
			return 0, readErr
		}
		if n == 0 {
			break
		}
	}

	elapsed := time.Since(start)
	if total == 0 {
		return 0, common.NewError("no data received")
	}
	return float64(total) / elapsed.Seconds(), nil
}

type zeroReader struct{}

var zeroChunk = make([]byte, 32*1024)

func (zeroReader) Read(p []byte) (int, error) {
	return copy(p, zeroChunk), nil
}

type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (c *countingReader) Count() int64 {
	return c.n.Load()
}

func measureUploadSpeed(client *http.Client, target string, duration time.Duration) (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()

	body := &countingReader{r: zeroReader{}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, body)
	if err != nil {
		return 0, err
	}
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/octet-stream")

	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		if ctx.Err() != context.DeadlineExceeded {
			return 0, err
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return 0, common.NewErrorf("unexpected status code: %d", resp.StatusCode)
		}
	}

	written := body.Count()
	if written == 0 {
		return 0, common.NewError("no data sent")
	}
	if elapsed <= 0 {
		elapsed = time.Since(start)
	}
	return float64(written) / elapsed.Seconds(), nil
}
