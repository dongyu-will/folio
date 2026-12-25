package notebook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type WebDAVConfig struct {
	BaseURL  string
	Username string
	Password string
	Client   *http.Client
}

type WebDAVSyncResult struct {
	Library         Library
	UploadedBooks   int
	DownloadedBooks int
	UploadedFiles   int
	DownloadedFiles int
	SyncedAt        int64
}

type webdavManifest struct {
	Version   int                       `json:"version"`
	UpdatedAt int64                     `json:"updatedAt"`
	Books     map[string]webdavBookMeta `json:"books"`
	Drawings  map[string]string         `json:"drawings,omitempty"`
}

type webdavBookMeta struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updatedAt"`
}

const (
	maxWebDAVRedirects  = 5
	webdavSyncStateFile = "webdav-sync-state.json"
)

type webdavSyncState struct {
	Version int                          `json:"version"`
	Servers map[string]map[string]string `json:"servers,omitempty"`
}

func webdavServerKey(base, username string) string {
	origin, normUser, ok := WebDAVSecretScope(base, username)
	if !ok {
		return sha256Hex([]byte(base + "\x00" + strings.TrimSpace(username)))
	}
	parsed, _ := url.Parse(base)
	pathPart := ""
	if parsed != nil {
		pathPart = strings.TrimRight(parsed.EscapedPath(), "/")
	}
	return sha256Hex([]byte(origin + pathPart + "\x00" + normUser))
}

func (s *Store) readWebDAVDrawingBaseline(serverKey string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(filepath.Join(s.dir, webdavSyncStateFile))
	if err != nil {
		return map[string]string{}
	}
	var st webdavSyncState
	if json.Unmarshal(data, &st) != nil || st.Servers == nil {
		return map[string]string{}
	}
	src := st.Servers[serverKey]
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (s *Store) writeWebDAVDrawingBaseline(serverKey string, hashes map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st webdavSyncState
	if data, err := os.ReadFile(filepath.Join(s.dir, webdavSyncStateFile)); err == nil {
		if err := json.Unmarshal(data, &st); err != nil {
			st = webdavSyncState{}
		}
	}
	if st.Servers == nil {
		st.Servers = make(map[string]map[string]string)
	}
	copied := make(map[string]string, len(hashes))
	for k, v := range hashes {
		copied[k] = v
	}
	st.Version = 1
	st.Servers[serverKey] = copied
	encoded, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	return WriteFile(filepath.Join(s.dir, webdavSyncStateFile), encoded)
}

func (s *Store) clearWebDAVDrawingBaselineLocked(fileKey string) {
	if fileKey == "" {
		return
	}
	statePath := filepath.Join(s.dir, webdavSyncStateFile)
	data, err := os.ReadFile(statePath)
	if err != nil {
		return
	}
	var st webdavSyncState
	if err := json.Unmarshal(data, &st); err != nil || len(st.Servers) == 0 {
		return
	}
	changed := false
	for srvKey, hashes := range st.Servers {
		if _, exists := hashes[fileKey]; exists {
			delete(hashes, fileKey)
			if len(hashes) == 0 {
				delete(st.Servers, srvKey)
			}
			changed = true
		}
	}
	if !changed {
		return
	}
	encoded, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = WriteFile(statePath, encoded)
}

func decodeRemoteDrawing(data []byte) (Drawing, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Drawing{}, errors.New("远端手写数据格式无效")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var cp drawingCheckpoint
	if err := dec.Decode(&cp); err != nil {
		return Drawing{}, err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Drawing{}, errors.New("远端手写数据包含多余内容")
	}
	return cp.Drawing, nil
}

func normalizeDrawingForSync(d Drawing) Drawing {
	out := Drawing{Ink: slices.Clone(d.Ink)}
	if len(d.Pages) > 0 {
		pages := make(map[string][]Stroke, len(d.Pages))
		for k, v := range d.Pages {
			if len(v) > 0 {
				pages[k] = slices.Clone(v)
			}
		}
		if len(pages) > 0 {
			out.Pages = pages
		}
	}
	return out
}

var (
	webdavMaxMetadataBytes = int64(32 << 20)  // 32 MiB JSON metadata cap
	webdavMaxBinaryBytes   = int64(512 << 20) // 512 MiB media/PDF cap
	errWebDAVTooLarge      = errors.New("WebDAV 远端文件体积超出安全上限，已取消下载")
)

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// SanitizeWebDAVURL strips any embedded userinfo, query parameters, or fragments from a WebDAV URL.
func SanitizeWebDAVURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed, false
	}
	if parsed.User == nil && parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == "" && parsed.RawFragment == "" {
		return trimmed, false
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String(), true
}

// WebDAVSecretScope normalizes a WebDAV URL origin and username for keychain scoping.
func WebDAVSecretScope(rawURL, username string) (origin, normUser string, ok bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", "", false
	}
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	var authority string
	switch {
	case port != "":
		authority = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		authority = "[" + host + "]"
	default:
		authority = host
	}
	return scheme + "://" + authority, strings.TrimSpace(username), true
}

// ValidateWebDAVBaseURL rejects embedded URL credentials and remote plaintext HTTP.
func ValidateWebDAVBaseURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("请输入 WebDAV 服务器地址")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) || parsed.Hostname() == "" {
		return errors.New("WebDAV 地址格式无效，需以 http:// 或 https:// 开头")
	}
	if parsed.User != nil {
		return errors.New("WebDAV 地址不能包含用户名或密码，请填写在下方的账户名与应用密码栏")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return errors.New("WebDAV 地址不能包含查询参数或片段，请填写纯净的目录地址")
	}
	if strings.EqualFold(parsed.Scheme, "http") && !isLoopbackHost(parsed.Hostname()) {
		return errors.New("为保护同步凭据，远程 WebDAV 地址必须使用 HTTPS（仅本机调试允许 HTTP）")
	}
	return nil
}

func (c WebDAVConfig) normalize() (string, *http.Client, error) {
	if err := ValidateWebDAVBaseURL(c.BaseURL); err != nil {
		return "", nil, err
	}
	raw := strings.TrimSpace(c.BaseURL)
	parsed, _ := url.Parse(raw)
	origScheme := strings.ToLower(parsed.Scheme)
	origOrigin, _, _ := WebDAVSecretScope(raw, "")
	base := strings.TrimRight(raw, "/")
	if !strings.HasSuffix(base, "/FolioSync") {
		base += "/FolioSync"
	}
	baseClient := c.Client
	if baseClient == nil {
		baseClient = &http.Client{Timeout: 45 * time.Second}
	}
	cloned := *baseClient
	prevCheck := baseClient.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxWebDAVRedirects {
			return errors.New("WebDAV 重定向次数过多，已中止请求")
		}
		if req.URL == nil || req.URL.User != nil {
			return errors.New("WebDAV 重定向目标不安全，已中止请求")
		}
		targetScheme := strings.ToLower(req.URL.Scheme)
		if targetScheme != "https" && !(targetScheme == "http" && origScheme == "http" && isLoopbackHost(req.URL.Hostname())) {
			return errors.New("WebDAV 重定向尝试降级到非 HTTPS 连接，已拒绝")
		}
		targetOrigin, _, ok := WebDAVSecretScope(req.URL.String(), "")
		if !ok || targetOrigin != origOrigin {
			return errors.New("WebDAV 不允许跨主机重定向，已阻止发送凭据")
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return base, &cloned, nil
}

var errWebDAVAuth = errors.New("WebDAV 认证失败，请检查用户名或密码")

func checkWebDAVAuth(status int) error {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return errWebDAVAuth
	}
	return nil
}

func (c WebDAVConfig) do(ctx context.Context, client *http.Client, method, targetURL string, body []byte, contentType string, headers ...[2]string) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	if c.Username != "" || c.Password != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, h := range headers {
		req.Header.Set(h[0], h[1])
	}
	return client.Do(req)
}

func (c WebDAVConfig) ensureDir(ctx context.Context, client *http.Client, dirURL string) error {
	resp, err := c.do(ctx, client, "MKCOL", strings.TrimRight(dirURL, "/")+"/", nil, "")
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if err := checkWebDAVAuth(resp.StatusCode); err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent, http.StatusMovedPermanently, http.StatusMethodNotAllowed:
		return nil
	default:
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		return fmt.Errorf("WebDAV 创建同步目录失败（HTTP %d）", resp.StatusCode)
	}
}

func (c WebDAVConfig) headExists(ctx context.Context, client *http.Client, targetURL string) (bool, error) {
	resp, err := c.do(ctx, client, http.MethodHead, targetURL, nil, "")
	if err != nil {
		return false, err
	}
	_ = resp.Body.Close()
	if err := checkWebDAVAuth(resp.StatusCode); err != nil {
		return false, err
	}
	return resp.StatusCode == http.StatusOK, nil
}

func (c WebDAVConfig) getBytes(ctx context.Context, client *http.Client, targetURL string, maxBytes int64) ([]byte, bool, error) {
	if maxBytes <= 0 {
		maxBytes = webdavMaxMetadataBytes
	}
	resp, err := c.do(ctx, client, http.MethodGet, targetURL, nil, "")
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if err := checkWebDAVAuth(resp.StatusCode); err != nil {
		return nil, false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("WebDAV 下载失败（HTTP %d）", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return nil, false, errWebDAVTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, false, errWebDAVTooLarge
	}
	return data, true, nil
}

func (c WebDAVConfig) putBytes(ctx context.Context, client *http.Client, targetURL string, data []byte, contentType string) error {
	resp, err := c.do(ctx, client, http.MethodPut, targetURL, data, contentType)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if err := checkWebDAVAuth(resp.StatusCode); err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV 上传失败（HTTP %d）", resp.StatusCode)
	}
	return nil
}

// TestWebDAV verifies connectivity and credentials against the configured server.
func TestWebDAV(ctx context.Context, cfg WebDAVConfig) error {
	base, client, err := cfg.normalize()
	if err != nil {
		return err
	}
	parentURL := strings.TrimRight(strings.TrimSuffix(base, "/FolioSync"), "/") + "/"
	resp, err := cfg.do(ctx, client, "PROPFIND", parentURL, nil, "", [2]string{"Depth", "0"})
	if err != nil {
		return fmt.Errorf("无法连接 WebDAV 服务器：%w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		// Fall back to OPTIONS when servers disable PROPFIND.
		optResp, optErr := cfg.do(ctx, client, http.MethodOptions, parentURL, nil, "")
		if optErr != nil {
			return fmt.Errorf("无法连接 WebDAV 服务器：%w", optErr)
		}
		_ = optResp.Body.Close()
		resp = optResp
	}
	if err := checkWebDAVAuth(resp.StatusCode); err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("WebDAV 服务返回异常状态（HTTP %d）", resp.StatusCode)
	}
	return nil
}

// SyncWebDAV performs bidirectional shard-level sync for books, drawings, media, and PDFs.
func (s *Store) SyncWebDAV(ctx context.Context, cfg WebDAVConfig) (WebDAVSyncResult, error) {
	if s == nil {
		return WebDAVSyncResult{}, errors.New("本地存储未初始化")
	}
	base, client, err := cfg.normalize()
	if err != nil {
		return WebDAVSyncResult{}, err
	}
	for _, dir := range []string{
		base,
		base + "/books",
		base + "/drawings",
		base + "/media",
		base + "/documents",
	} {
		if err := cfg.ensureDir(ctx, client, dir); err != nil {
			return WebDAVSyncResult{}, err
		}
	}

	s.mu.Lock()
	localLib, err := s.read()
	s.mu.Unlock()
	if err != nil {
		return WebDAVSyncResult{}, err
	}

	var remoteManifest webdavManifest
	if data, found, err := cfg.getBytes(ctx, client, base+"/sync-manifest.json", webdavMaxMetadataBytes); err != nil {
		return WebDAVSyncResult{}, err
	} else if found {
		if err := json.Unmarshal(data, &remoteManifest); err != nil {
			return WebDAVSyncResult{}, fmt.Errorf("无法解析远端同步清单：%w", err)
		}
	}
	if remoteManifest.Books == nil {
		remoteManifest.Books = map[string]webdavBookMeta{}
	}
	if remoteManifest.Drawings == nil {
		remoteManifest.Drawings = map[string]string{}
	}

	var remoteIdx libraryIndex
	if data, found, err := cfg.getBytes(ctx, client, base+"/index.json", webdavMaxMetadataBytes); err != nil {
		return WebDAVSyncResult{}, err
	} else if found {
		if err := json.Unmarshal(data, &remoteIdx); err != nil {
			return WebDAVSyncResult{}, fmt.Errorf("无法解析远端笔记索引：%w", err)
		}
	}

	localByID := make(map[string]Book, len(localLib.Books))
	localOrder := make([]string, 0, len(localLib.Books))
	for _, b := range localLib.Books {
		localByID[b.ID] = b
		localOrder = append(localOrder, b.ID)
	}
	remoteByID := make(map[string]Book)
	for _, entry := range remoteIdx.Books {
		fileName := filepath.Base(entry.File)
		if fileName == "" || fileName == "." {
			fileName = bookFileName(entry.ID)
		}
		data, found, err := cfg.getBytes(ctx, client, base+"/books/"+fileName, webdavMaxMetadataBytes)
		if err != nil {
			return WebDAVSyncResult{}, err
		}
		if !found {
			continue
		}
		var rb Book
		if err := json.Unmarshal(data, &rb); err != nil {
			continue
		}
		remoteByID[rb.ID] = rb
		if _, exists := localByID[rb.ID]; !exists {
			localOrder = append(localOrder, rb.ID)
		}
	}

	var res WebDAVSyncResult
	mergedBooks := make([]Book, 0, len(localOrder))
	toUploadBooks := make([]Book, 0)
	dirtyLocalBooks := make(map[string]bool)
	remoteOnlyBooks := make(map[string]bool)

	for _, id := range localOrder {
		lb, hasLocal := localByID[id]
		rb, hasRemote := remoteByID[id]
		switch {
		case hasLocal && !hasRemote:
			mergedBooks = append(mergedBooks, lb)
			toUploadBooks = append(toUploadBooks, lb)
		case !hasLocal && hasRemote:
			mergedBooks = append(mergedBooks, rb)
			dirtyLocalBooks[id] = true
			remoteOnlyBooks[id] = true
			res.DownloadedBooks++
		case hasLocal && hasRemote:
			merged, localChanged, remoteChanged := mergeBooksForSync(lb, rb)
			mergedBooks = append(mergedBooks, merged)
			if localChanged {
				dirtyLocalBooks[id] = true
				res.DownloadedBooks++
			}
			if remoteChanged {
				toUploadBooks = append(toUploadBooks, merged)
			}
		}
	}

	mergedLib := Library{Books: mergedBooks}
	if len(dirtyLocalBooks) > 0 {
		s.mu.Lock()
		writeErr := s.writeAllShards(mergedLib, dirtyLocalBooks)
		s.mu.Unlock()
		if writeErr != nil {
			return WebDAVSyncResult{}, writeErr
		}
	}

	// Sync referenced media & PDF documents.
	mediaSet := map[string]bool{}
	for name := range referencedMedia(mergedBooks) {
		if mediaName.MatchString(name) {
			mediaSet[name] = true
		}
	}
	docSet := map[string]bool{}
	for _, b := range mergedBooks {
		for _, doc := range b.Documents {
			if pdfID.MatchString(doc.ID) {
				docSet[doc.ID] = true
			}
		}
	}

	for name := range mediaSet {
		dl, ul, err := cfg.syncImmutableFile(ctx, client, s.MediaPath(name), base+"/media/"+name, "application/octet-stream")
		if err != nil {
			return WebDAVSyncResult{}, err
		}
		res.DownloadedFiles += dl
		res.UploadedFiles += ul
	}

	for docID := range docSet {
		dl, ul, err := cfg.syncImmutableFile(ctx, client, s.DocumentPath(docID), base+"/documents/"+docID+".pdf", "application/pdf")
		if err != nil {
			return WebDAVSyncResult{}, err
		}
		res.DownloadedFiles += dl
		res.UploadedFiles += ul
	}

	// Sync per-book drawings using local per-server baseline hashes & stroke-union merge.
	serverKey := webdavServerKey(base, cfg.Username)
	localBaseline := s.readWebDAVDrawingBaseline(serverKey)
	nextLocalBaseline := make(map[string]string, len(mergedBooks))
	newDrawingHashes := make(map[string]string, len(mergedBooks))
	for _, b := range mergedBooks {
		localDrawing, rec, err := s.ReadDrawingWithRecovery(b.ID)
		localSalvaged := rec.Recovered || rec.FromSalvage
		if err != nil {
			return WebDAVSyncResult{}, fmt.Errorf("读取手写记录失败：%w", err)
		}
		localDrawing = normalizeDrawingForSync(localDrawing)
		localData, _ := json.Marshal(localDrawing)
		localHash := sha256Hex(localData)
		fileKey := drawingFileName(b.ID)
		remoteURL := base + "/drawings/" + fileKey
		prevHash := localBaseline[fileKey]
		if remoteOnlyBooks[b.ID] {
			prevHash = ""
		}

		remoteData, found, err := cfg.getBytes(ctx, client, remoteURL, webdavMaxMetadataBytes)
		if err != nil {
			return WebDAVSyncResult{}, err
		}
		if !found {
			if !isEmptyDrawing(localDrawing) {
				if err := cfg.putBytes(ctx, client, remoteURL, localData, "application/json"); err != nil {
					return WebDAVSyncResult{}, err
				}
				res.UploadedFiles++
			}
			newDrawingHashes[fileKey] = localHash
			nextLocalBaseline[fileKey] = localHash
			continue
		}

		remoteDrawing, err := decodeRemoteDrawing(remoteData)
		if err != nil {
			if mh := remoteManifest.Drawings[fileKey]; mh != "" {
				newDrawingHashes[fileKey] = mh
			}
			if prevHash != "" {
				nextLocalBaseline[fileKey] = prevHash
			}
			continue
		}
		remoteDrawing = normalizeDrawingForSync(remoteDrawing)
		remoteData, _ = json.Marshal(remoteDrawing)
		remoteHash := sha256Hex(remoteData)
		if remoteHash == localHash {
			if localSalvaged {
				if err := s.SaveDrawing(b.ID, remoteDrawing); err != nil {
					return WebDAVSyncResult{}, err
				}
			}
			newDrawingHashes[fileKey] = localHash
			nextLocalBaseline[fileKey] = localHash
			continue
		}

		localEmpty := isEmptyDrawing(localDrawing)
		remoteEmpty := isEmptyDrawing(remoteDrawing)

		switch {
		case localSalvaged && !remoteEmpty:
			// Never overwrite an intact remote drawing with a salvaged local prefix.
			repaired := normalizeDrawingForSync(mergeSalvagedDrawing(localDrawing, remoteDrawing))
			repairedData, _ := json.Marshal(repaired)
			repairedHash := sha256Hex(repairedData)
			if err := s.SaveDrawing(b.ID, repaired); err != nil {
				return WebDAVSyncResult{}, err
			}
			res.DownloadedFiles++
			if repairedHash != remoteHash {
				if err := cfg.putBytes(ctx, client, remoteURL, repairedData, "application/json"); err != nil {
					return WebDAVSyncResult{}, err
				}
				res.UploadedFiles++
			}
			newDrawingHashes[fileKey] = repairedHash
			nextLocalBaseline[fileKey] = repairedHash
		case prevHash != "" && prevHash == localHash && prevHash != remoteHash:
			if err := s.SaveDrawing(b.ID, remoteDrawing); err != nil {
				return WebDAVSyncResult{}, err
			}
			res.DownloadedFiles++
			newDrawingHashes[fileKey] = remoteHash
			nextLocalBaseline[fileKey] = remoteHash
		case prevHash != "" && prevHash == remoteHash && prevHash != localHash:
			if err := cfg.putBytes(ctx, client, remoteURL, localData, "application/json"); err != nil {
				return WebDAVSyncResult{}, err
			}
			res.UploadedFiles++
			newDrawingHashes[fileKey] = localHash
			nextLocalBaseline[fileKey] = localHash
		case prevHash == "" && localEmpty && !remoteEmpty:
			if err := s.SaveDrawing(b.ID, remoteDrawing); err != nil {
				return WebDAVSyncResult{}, err
			}
			res.DownloadedFiles++
			newDrawingHashes[fileKey] = remoteHash
			nextLocalBaseline[fileKey] = remoteHash
		case prevHash == "" && remoteEmpty && !localEmpty:
			if err := cfg.putBytes(ctx, client, remoteURL, localData, "application/json"); err != nil {
				return WebDAVSyncResult{}, err
			}
			res.UploadedFiles++
			newDrawingHashes[fileKey] = localHash
			nextLocalBaseline[fileKey] = localHash
		default:
			mergedDrawing := normalizeDrawingForSync(mergeDrawingsForSync(localDrawing, remoteDrawing))
			mergedData, _ := json.Marshal(mergedDrawing)
			mergedHash := sha256Hex(mergedData)
			if mergedHash != localHash {
				if err := s.SaveDrawing(b.ID, mergedDrawing); err != nil {
					return WebDAVSyncResult{}, err
				}
			}
			if mergedHash != remoteHash {
				if err := cfg.putBytes(ctx, client, remoteURL, mergedData, "application/json"); err != nil {
					return WebDAVSyncResult{}, err
				}
				res.UploadedFiles++
			} else {
				res.DownloadedFiles++
			}
			newDrawingHashes[fileKey] = mergedHash
			nextLocalBaseline[fileKey] = mergedHash
		}
	}

	for _, b := range toUploadBooks {
		data, err := json.Marshal(b)
		if err != nil {
			return WebDAVSyncResult{}, err
		}
		if err := cfg.putBytes(ctx, client, base+"/books/"+bookFileName(b.ID), data, "application/json"); err != nil {
			return WebDAVSyncResult{}, err
		}
		res.UploadedBooks++
	}

	now := time.Now().Unix()
	idxBytes, err := json.Marshal(makeIndex(mergedBooks))
	if err != nil {
		return WebDAVSyncResult{}, err
	}
	if len(toUploadBooks) > 0 || len(dirtyLocalBooks) > 0 || len(remoteIdx.Books) != len(mergedBooks) {
		if err := cfg.putBytes(ctx, client, base+"/index.json", idxBytes, "application/json"); err != nil {
			return WebDAVSyncResult{}, err
		}
	}

	nextManifest := webdavManifest{
		Version:   1,
		UpdatedAt: now,
		Books:     make(map[string]webdavBookMeta, len(mergedBooks)),
		Drawings:  newDrawingHashes,
	}
	for _, b := range mergedBooks {
		nextManifest.Books[b.ID] = webdavBookMeta{
			ID:        b.ID,
			Title:     b.Title,
			UpdatedAt: bookMaxUpdatedAt(b),
		}
	}
	manifestBytes, err := json.MarshalIndent(nextManifest, "", "  ")
	if err != nil {
		return WebDAVSyncResult{}, err
	}
	if err := cfg.putBytes(ctx, client, base+"/sync-manifest.json", manifestBytes, "application/json"); err != nil {
		return WebDAVSyncResult{}, err
	}
	if err := s.writeWebDAVDrawingBaseline(serverKey, nextLocalBaseline); err != nil {
		return WebDAVSyncResult{}, err
	}

	res.Library = mergedLib
	res.SyncedAt = now
	return res, nil
}

func (c WebDAVConfig) syncImmutableFile(ctx context.Context, client *http.Client, localPath, remoteURL, contentType string) (downloaded, uploaded int, err error) {
	if localPath == "" {
		return 0, 0, nil
	}
	if _, err := os.Stat(localPath); errors.Is(err, os.ErrNotExist) {
		data, found, err := c.getBytes(ctx, client, remoteURL, webdavMaxBinaryBytes)
		if err != nil || !found {
			return 0, 0, err
		}
		if err := os.MkdirAll(filepath.Dir(localPath), 0700); err != nil {
			return 0, 0, err
		}
		if _, err := writeImmutableFile(localPath, data); err != nil {
			return 0, 0, err
		}
		return 1, 0, nil
	}
	exists, err := c.headExists(ctx, client, remoteURL)
	if err != nil || exists {
		return 0, 0, err
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return 0, 0, nil
	}
	if err := c.putBytes(ctx, client, remoteURL, data, contentType); err != nil {
		return 0, 0, err
	}
	return 0, 1, nil
}

func isEmptyDrawing(d Drawing) bool {
	return len(d.Ink) == 0 && len(d.Pages) == 0
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func drawingFileName(bookID string) string {
	if topic := bookTopicID(bookID); topic != "" {
		bookID = "topic:" + topic
	}
	return fmt.Sprintf("%x.json", sha256.Sum256([]byte(bookID)))
}

func bookMaxUpdatedAt(b Book) int64 {
	var best int64
	for _, n := range b.Notes {
		if n.UpdatedAt > best {
			best = n.UpdatedAt
		}
	}
	return best
}

func mergeBooksForSync(local, remote Book) (merged Book, localChanged, remoteChanged bool) {
	lbBytes, _ := json.Marshal(local)
	rbBytes, _ := json.Marshal(remote)
	if bytes.Equal(lbBytes, rbBytes) {
		return local, false, false
	}

	merged = local
	if bookMaxUpdatedAt(remote) > bookMaxUpdatedAt(local) && remote.Title != "" {
		merged.Title = remote.Title
	}
	merged.Documents, _ = mergeDocuments(local.Documents, remote.Documents)
	merged.PDFsScanned = local.PDFsScanned || remote.PDFsScanned

	localMap := make(map[string]Note, len(local.Notes))
	order := make([]string, 0, len(local.Notes))
	for _, n := range local.Notes {
		localMap[n.ID] = n
		order = append(order, n.ID)
	}
	remoteMap := make(map[string]Note, len(remote.Notes))
	for _, n := range remote.Notes {
		remoteMap[n.ID] = n
		if _, ok := localMap[n.ID]; !ok {
			order = append(order, n.ID)
		}
	}

	mergedNotes := make([]Note, 0, len(order))
	for _, id := range order {
		ln, hasL := localMap[id]
		rn, hasR := remoteMap[id]
		switch {
		case hasL && !hasR:
			mergedNotes = append(mergedNotes, ln)
		case !hasL && hasR:
			mergedNotes = append(mergedNotes, rn)
		default:
			winner := ln
			loser := rn
			if rn.UpdatedAt > ln.UpdatedAt {
				winner = rn
				loser = ln
			} else if rn.UpdatedAt == ln.UpdatedAt {
				// Prefer edited note on timestamp ties.
				lScore := boolScore(ln.TitleEdited) + boolScore(ln.BodyEdited) + boolScore(ln.MetaEdited)
				rScore := boolScore(rn.TitleEdited) + boolScore(rn.BodyEdited) + boolScore(rn.MetaEdited)
				if rScore > lScore {
					winner = rn
					loser = ln
				}
			}
			winner.Children = appendUnique(winner.Children, loser.Children)
			winner.Tags = NormalizeTags(appendUnique(winner.Tags, loser.Tags))
			if len(winner.MaskRects) == 0 && len(loser.MaskRects) > 0 {
				winner.MaskRects = slices.Clone(loser.MaskRects)
			}
			mergedNotes = append(mergedNotes, winner)
		}
	}
	merged.Notes = mergedNotes
	merged.Roots = appendUnique(merged.Roots, remote.Roots)

	mergedBytes, _ := json.Marshal(merged)
	localChanged = !bytes.Equal(lbBytes, mergedBytes)
	remoteChanged = !bytes.Equal(rbBytes, mergedBytes)
	return merged, localChanged, remoteChanged
}

func appendUnique(dst, src []string) []string {
	for _, v := range src {
		if !slices.Contains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}

func boolScore(v bool) int {
	if v {
		return 1
	}
	return 0
}

func mergeDrawingsForSync(local, remote Drawing) Drawing {
	ink := appendMissingStrokes(nil, local.Ink)
	ink = appendMissingStrokes(ink, remote.Ink)
	out := Drawing{Ink: ink}
	if len(local.Pages) > 0 || len(remote.Pages) > 0 {
		pages := make(map[string][]Stroke, len(local.Pages)+len(remote.Pages))
		for k, lv := range local.Pages {
			if len(lv) > 0 {
				pages[k] = appendMissingStrokes(nil, lv)
			}
		}
		for k, rv := range remote.Pages {
			if len(rv) == 0 {
				continue
			}
			pages[k] = appendMissingStrokes(pages[k], rv)
		}
		if len(pages) > 0 {
			out.Pages = pages
		}
	}
	return out
}

func appendMissingStrokes(dst, extra []Stroke) []Stroke {
	for _, st := range extra {
		if !slices.ContainsFunc(dst, func(existing Stroke) bool { return sameStroke(existing, st) }) {
			dst = append(dst, st)
		}
	}
	return dst
}

func mergeSalvagedDrawing(local, remote Drawing) Drawing {
	out := Drawing{
		Ink: appendMissingStrokes(slices.Clone(remote.Ink), local.Ink),
	}
	if len(remote.Pages) > 0 || len(local.Pages) > 0 {
		out.Pages = make(map[string][]Stroke, len(remote.Pages)+len(local.Pages))
		for k, v := range remote.Pages {
			out.Pages[k] = slices.Clone(v)
		}
		for k, lv := range local.Pages {
			if len(lv) == 0 {
				continue
			}
			out.Pages[k] = appendMissingStrokes(out.Pages[k], lv)
		}
		if len(out.Pages) == 0 {
			out.Pages = nil
		}
	}
	return out
}
