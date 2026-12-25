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
	Version        int                       `json:"version"`
	UpdatedAt      int64                     `json:"updatedAt"`
	Books          map[string]webdavBookMeta `json:"books"`
	Drawings       map[string]string         `json:"drawings,omitempty"`
	DeletedBooks   map[string]int64          `json:"deletedBooks,omitempty"`
	PendingDeletes []string                  `json:"pendingDeletes,omitempty"`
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

func (c WebDAVConfig) deleteResource(ctx context.Context, client *http.Client, targetURL string) error {
	resp, err := c.do(ctx, client, http.MethodDelete, targetURL, nil, "")
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if err := checkWebDAVAuth(resp.StatusCode); err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("WebDAV 删除远端文件失败（HTTP %d）", resp.StatusCode)
	}
}

type syncBookPlan struct {
	mergedBooks         []Book
	mergedDeletedBooks  map[string]int64
	toUploadBooks       []Book
	dirtyLocalBooks     map[string]bool
	remoteOnlyBooks     map[string]bool
	deletedLocalBooks   []string
	toDeleteRemoteBooks []string
	downloadedBooks     int
	indexChanged        bool
}

func (s *Store) dirtyLocalDrawingsForTombstones(books []Book, tombstones map[string]int64, localBaseline map[string]string) (map[string]bool, error) {
	if len(tombstones) == 0 || len(books) == 0 {
		return nil, nil
	}
	var dirty map[string]bool
	for _, b := range books {
		if tombstones[b.ID] <= 0 {
			continue
		}
		d, _, err := s.ReadDrawingWithRecovery(b.ID)
		if err != nil {
			return nil, fmt.Errorf("读取手写记录失败：%w", err)
		}
		d = normalizeDrawingForSync(d)
		data, _ := json.Marshal(d)
		localHash := sha256Hex(data)
		prevHash := localBaseline[drawingFileName(b.ID)]
		if (prevHash != "" && localHash != prevHash) || (prevHash == "" && !isEmptyDrawing(d)) {
			if dirty == nil {
				dirty = make(map[string]bool)
			}
			dirty[b.ID] = true
		}
	}
	return dirty, nil
}

func reconcileLibraryForSync(localLib Library, localDeleted map[string]int64, remoteByID map[string]Book, remoteDeleted map[string]int64, dirtyLocalDrawings map[string]bool, now int64) syncBookPlan {
	mergedDeleted := mergeTombstones(localDeleted, remoteDeleted, now)
	localByID := make(map[string]Book, len(localLib.Books))
	order := make([]string, 0, len(localLib.Books)+len(remoteByID))
	seenID := make(map[string]bool, len(localLib.Books)+len(remoteByID))
	for _, b := range localLib.Books {
		localByID[b.ID] = b
		if !seenID[b.ID] {
			seenID[b.ID] = true
			order = append(order, b.ID)
		}
	}
	for id := range remoteByID {
		if !seenID[id] {
			seenID[id] = true
			order = append(order, id)
		}
	}

	plan := syncBookPlan{
		mergedBooks:     make([]Book, 0, len(order)),
		dirtyLocalBooks: make(map[string]bool),
		remoteOnlyBooks: make(map[string]bool),
	}
	for _, id := range order {
		lb, hasLocal := localByID[id]
		rb, hasRemote := remoteByID[id]
		if tombTS := mergedDeleted[id]; tombTS > 0 {
			localSurvives := hasLocal && (bookMaxUpdatedAt(lb) > tombTS || dirtyLocalDrawings[id])
			remoteSurvives := hasRemote && bookMaxUpdatedAt(rb) > tombTS
			if localSurvives || remoteSurvives {
				delete(mergedDeleted, id)
				if hasLocal && dirtyLocalDrawings[id] && bookMaxUpdatedAt(lb) <= tombTS {
					lb.UpdatedAt = max(now, max(lb.UpdatedAt, tombTS+1))
					plan.dirtyLocalBooks[id] = true
				}
				if !localSurvives {
					hasLocal = false
				}
				if !remoteSurvives {
					hasRemote = false
				}
			} else {
				if hasLocal {
					plan.deletedLocalBooks = append(plan.deletedLocalBooks, id)
					hasLocal = false
				}
				if hasRemote {
					plan.toDeleteRemoteBooks = append(plan.toDeleteRemoteBooks, id)
					hasRemote = false
				}
			}
		}
		switch {
		case hasLocal && !hasRemote:
			plan.mergedBooks = append(plan.mergedBooks, lb)
			plan.toUploadBooks = append(plan.toUploadBooks, lb)
		case !hasLocal && hasRemote:
			plan.mergedBooks = append(plan.mergedBooks, rb)
			plan.dirtyLocalBooks[id] = true
			plan.remoteOnlyBooks[id] = true
			plan.downloadedBooks++
		case hasLocal && hasRemote:
			merged, localChanged, remoteChanged := mergeBooksForSync(lb, rb)
			plan.mergedBooks = append(plan.mergedBooks, merged)
			if localChanged {
				plan.dirtyLocalBooks[id] = true
				plan.downloadedBooks++
			}
			if remoteChanged {
				plan.toUploadBooks = append(plan.toUploadBooks, merged)
			}
		}
	}
	for _, b := range plan.mergedBooks {
		delete(mergedDeleted, b.ID)
	}
	if len(mergedDeleted) == 0 {
		mergedDeleted = nil
	}
	plan.mergedDeletedBooks = mergedDeleted
	plan.indexChanged = len(plan.deletedLocalBooks) > 0 ||
		len(plan.dirtyLocalBooks) > 0 ||
		len(plan.toUploadBooks) > 0 ||
		len(plan.toDeleteRemoteBooks) > 0 ||
		!tombstoneMapsEqual(localDeleted, mergedDeleted)
	return plan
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
	snapRev := s.rev
	localIdx, _, idxErr := s.readIndex()
	var localLib Library
	if idxErr == nil {
		localLib, err = s.read()
	} else {
		err = idxErr
	}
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
	}

	now := webdavNowUnix()
	serverKey := webdavServerKey(base, cfg.Username)
	localBaseline := s.readWebDAVDrawingBaseline(serverKey)
	remoteDeleted := mergeTombstones(remoteManifest.DeletedBooks, remoteIdx.DeletedBooks, now)
	initialTombstones := mergeTombstones(localIdx.DeletedBooks, remoteDeleted, now)
	dirtyLocalDrawings, err := s.dirtyLocalDrawingsForTombstones(localLib.Books, initialTombstones, localBaseline)
	if err != nil {
		return WebDAVSyncResult{}, err
	}
	plan := reconcileLibraryForSync(localLib, localIdx.DeletedBooks, remoteByID, remoteDeleted, dirtyLocalDrawings, now)

	var res WebDAVSyncResult
	s.mu.Lock()
	if s.rev != snapRev {
		liveIdx, _, liveIdxErr := s.readIndex()
		if liveIdxErr != nil {
			s.mu.Unlock()
			return WebDAVSyncResult{}, liveIdxErr
		}
		liveLib, liveErr := s.read()
		if liveErr != nil {
			s.mu.Unlock()
			return WebDAVSyncResult{}, liveErr
		}
		liveTombstones := mergeTombstones(liveIdx.DeletedBooks, remoteDeleted, now)
		liveDirtyDrawings, dirtyErr := s.dirtyLocalDrawingsForTombstones(liveLib.Books, liveTombstones, localBaseline)
		if dirtyErr != nil {
			s.mu.Unlock()
			return WebDAVSyncResult{}, dirtyErr
		}
		plan = reconcileLibraryForSync(liveLib, liveIdx.DeletedBooks, remoteByID, remoteDeleted, liveDirtyDrawings, now)
	}
	if plan.indexChanged {
		for _, b := range plan.mergedBooks {
			if !plan.dirtyLocalBooks[b.ID] {
				continue
			}
			if err := s.writeBook(b); err != nil {
				s.mu.Unlock()
				return WebDAVSyncResult{}, err
			}
		}
		if err := s.writeIndex(makeIndexWithDeleted(plan.mergedBooks, plan.mergedDeletedBooks)); err != nil {
			s.mu.Unlock()
			return WebDAVSyncResult{}, err
		}
		for _, id := range plan.deletedLocalBooks {
			_ = os.Remove(filepath.Join(s.booksDir(), bookFileName(id)))
			s.deleteDrawing(id)
			s.clearWebDAVDrawingBaselineLocked(drawingFileName(id))
		}
		if len(plan.deletedLocalBooks) > 0 {
			s.gcMedia(plan.mergedBooks)
			s.gcDocuments(plan.mergedBooks)
		}
	}
	postCommitRev := s.rev
	s.mu.Unlock()

	res.DownloadedBooks = plan.downloadedBooks
	mergedBooks := plan.mergedBooks
	mergedLib := Library{Books: mergedBooks}
	toUploadBooks := plan.toUploadBooks
	remoteOnlyBooks := plan.remoteOnlyBooks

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

	survivingIDs := make(map[string]bool, len(mergedBooks))
	for _, b := range mergedBooks {
		survivingIDs[b.ID] = true
	}
	var pendingDeletes []string
	for _, id := range appendUnique(slices.Clone(remoteManifest.PendingDeletes), plan.toDeleteRemoteBooks) {
		if id != "" && !survivingIDs[id] && !slices.Contains(pendingDeletes, id) {
			pendingDeletes = append(pendingDeletes, id)
		}
	}
	for id := range plan.mergedDeletedBooks {
		if survivingIDs[id] || slices.Contains(pendingDeletes, id) {
			continue
		}
		_, inRemoteBooks := remoteManifest.Books[id]
		_, inRemoteDrawings := remoteManifest.Drawings[drawingFileName(id)]
		if inRemoteBooks || inRemoteDrawings {
			pendingDeletes = append(pendingDeletes, id)
		}
	}

	idxBytes, err := json.Marshal(makeIndexWithDeleted(mergedBooks, plan.mergedDeletedBooks))
	if err != nil {
		return WebDAVSyncResult{}, err
	}
	if len(toUploadBooks) > 0 || len(plan.dirtyLocalBooks) > 0 || len(pendingDeletes) > 0 ||
		len(remoteIdx.Books) != len(mergedBooks) || !tombstoneMapsEqual(remoteIdx.DeletedBooks, plan.mergedDeletedBooks) {
		if err := cfg.putBytes(ctx, client, base+"/index.json", idxBytes, "application/json"); err != nil {
			return WebDAVSyncResult{}, err
		}
	}

	nextManifest := webdavManifest{
		Version:        1,
		UpdatedAt:      now,
		Books:          make(map[string]webdavBookMeta, len(mergedBooks)),
		Drawings:       newDrawingHashes,
		DeletedBooks:   plan.mergedDeletedBooks,
		PendingDeletes: pendingDeletes,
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
	// Persist DeletedBooks and PendingDeletes durably BEFORE deleting remote shards.
	if err := cfg.putBytes(ctx, client, base+"/sync-manifest.json", manifestBytes, "application/json"); err != nil {
		return WebDAVSyncResult{}, err
	}
	if len(pendingDeletes) > 0 {
		for _, id := range pendingDeletes {
			if err := cfg.deleteResource(ctx, client, base+"/books/"+bookFileName(id)); err != nil {
				return WebDAVSyncResult{}, err
			}
			if err := cfg.deleteResource(ctx, client, base+"/drawings/"+drawingFileName(id)); err != nil {
				return WebDAVSyncResult{}, err
			}
		}
		nextManifest.PendingDeletes = nil
		cleanManifestBytes, err := json.MarshalIndent(nextManifest, "", "  ")
		if err != nil {
			return WebDAVSyncResult{}, err
		}
		if err := cfg.putBytes(ctx, client, base+"/sync-manifest.json", cleanManifestBytes, "application/json"); err != nil {
			return WebDAVSyncResult{}, err
		}
	}
	if err := s.writeWebDAVDrawingBaseline(serverKey, nextLocalBaseline); err != nil {
		return WebDAVSyncResult{}, err
	}

	s.mu.Lock()
	if s.rev != postCommitRev {
		if liveLib, liveErr := s.read(); liveErr == nil {
			mergedLib = liveLib
		}
	}
	s.mu.Unlock()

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
	best := b.UpdatedAt
	for _, n := range b.Notes {
		if n.UpdatedAt > best {
			best = n.UpdatedAt
		}
		if n.ParentUpdatedAt > best {
			best = n.ParentUpdatedAt
		}
	}
	for _, d := range b.Documents {
		if d.LastPageUpdatedAt > best {
			best = d.LastPageUpdatedAt
		}
	}
	for _, ts := range b.DeletedNoteAt {
		if ts > best {
			best = ts
		}
	}
	return best
}

func buildStructuralParentMap(b Book) map[string]string {
	parent := make(map[string]string, len(b.Notes))
	for _, id := range b.Roots {
		if _, exists := parent[id]; !exists {
			parent[id] = ""
		}
	}
	for _, n := range b.Notes {
		for _, cid := range n.Children {
			if _, exists := parent[cid]; !exists {
				parent[cid] = n.ID
			}
		}
	}
	return parent
}

func mergeBooksForSync(local, remote Book) (merged Book, localChanged, remoteChanged bool) {
	lbBytes, _ := json.Marshal(local)
	rbBytes, _ := json.Marshal(remote)
	if bytes.Equal(lbBytes, rbBytes) {
		return local, false, false
	}

	now := webdavNowUnix()
	merged = local
	if bookMaxUpdatedAt(remote) > bookMaxUpdatedAt(local) && remote.Title != "" {
		merged.Title = remote.Title
	}
	merged.UpdatedAt = max(local.UpdatedAt, remote.UpdatedAt)
	merged.Documents, _ = mergeDocuments(slices.Clone(local.Documents), remote.Documents)
	merged.PDFsScanned = local.PDFsScanned || remote.PDFsScanned

	mergedDeletedAt := mergeTombstones(local.DeletedNoteAt, remote.DeletedNoteAt, now)
	mergedDeletedLegacy := appendUnique(slices.Clone(local.DeletedNotes), remote.DeletedNotes)
	legacyDeletedSet := make(map[string]bool, len(mergedDeletedLegacy))
	for _, id := range mergedDeletedLegacy {
		legacyDeletedSet[id] = true
	}

	localMap := make(map[string]Note, len(local.Notes))
	order := make([]string, 0, len(local.Notes)+len(remote.Notes))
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

	localParent := buildStructuralParentMap(local)
	remoteParent := buildStructuralParentMap(remote)

	mergedNotes := make([]Note, 0, len(order))
	surviving := make(map[string]bool, len(order))
	canonicalParent := make(map[string]string, len(order))
	canonicalParentTS := make(map[string]int64, len(order))

	for _, id := range order {
		ln, hasL := localMap[id]
		rn, hasR := remoteMap[id]
		var winner Note
		remoteWon := false
		switch {
		case hasL && !hasR:
			winner = ln
		case !hasL && hasR:
			winner = rn
			remoteWon = true
		default:
			winner = ln
			if rn.UpdatedAt > ln.UpdatedAt {
				winner = rn
				remoteWon = true
			} else if rn.UpdatedAt == ln.UpdatedAt {
				// Prefer edited note on timestamp ties.
				lScore := boolScore(ln.TitleEdited) + boolScore(ln.BodyEdited) + boolScore(ln.MetaEdited)
				rScore := boolScore(rn.TitleEdited) + boolScore(rn.BodyEdited) + boolScore(rn.MetaEdited)
				if rScore > lScore {
					winner = rn
					remoteWon = true
				}
			}
		}

		// Filter deleted notes using timestamped tombstones first, legacy list second.
		if tombTS := mergedDeletedAt[id]; tombTS > 0 {
			if tombTS >= winner.UpdatedAt {
				continue
			}
			delete(mergedDeletedAt, id)
		} else if legacyDeletedSet[id] && !winner.TitleEdited && !winner.BodyEdited && !winner.MetaEdited {
			continue
		}

		// Winner-takes-field semantics: removed tags and cleared MaskRects stay removed.
		winner.Tags = NormalizeTags(winner.Tags)
		winner.MaskRects = slices.Clone(winner.MaskRects)
		winner.Children = nil

		var pid string
		var pts int64
		switch {
		case hasL && hasR:
			if rn.ParentUpdatedAt > ln.ParentUpdatedAt {
				pid, pts = rn.ParentID, rn.ParentUpdatedAt
			} else if ln.ParentUpdatedAt > rn.ParentUpdatedAt {
				pid, pts = ln.ParentID, ln.ParentUpdatedAt
			} else if ln.ParentUpdatedAt > 0 {
				pid, pts = winner.ParentID, winner.ParentUpdatedAt
			} else {
				if remoteWon {
					if p, ok := remoteParent[id]; ok {
						pid = p
					} else {
						pid = localParent[id]
					}
				} else if p, ok := localParent[id]; ok {
					pid = p
				} else {
					pid = remoteParent[id]
				}
			}
		case hasL:
			if ln.ParentUpdatedAt > 0 {
				pid, pts = ln.ParentID, ln.ParentUpdatedAt
			} else {
				pid = localParent[id]
			}
		default:
			if rn.ParentUpdatedAt > 0 {
				pid, pts = rn.ParentID, rn.ParentUpdatedAt
			} else {
				pid = remoteParent[id]
			}
		}
		canonicalParent[id] = pid
		canonicalParentTS[id] = pts
		surviving[id] = true
		mergedNotes = append(mergedNotes, winner)
	}

	// Ensure every canonical parent exists and forms an acyclic single-parent tree.
	for _, id := range order {
		if !surviving[id] {
			continue
		}
		p := canonicalParent[id]
		if p != "" && !surviving[p] {
			if lp, ok := localParent[id]; ok && lp != "" && surviving[lp] {
				p = lp
			} else if rp, ok := remoteParent[id]; ok && rp != "" && surviving[rp] {
				p = rp
			} else {
				p = ""
			}
		}
		if p == id {
			p = ""
		}
		canonicalParent[id] = p
	}
	for _, n := range mergedNotes {
		visited := map[string]bool{n.ID: true}
		cur := canonicalParent[n.ID]
		for cur != "" {
			if visited[cur] {
				canonicalParent[n.ID] = ""
				break
			}
			visited[cur] = true
			cur = canonicalParent[cur]
		}
	}

	// Rebuild Roots and Children strictly from canonicalParent while preserving sibling order.
	placed := make(map[string]bool, len(mergedNotes))
	roots := make([]string, 0, len(local.Roots)+len(remote.Roots))
	for _, cid := range appendUnique(slices.Clone(local.Roots), remote.Roots) {
		if surviving[cid] && !placed[cid] && canonicalParent[cid] == "" {
			placed[cid] = true
			roots = append(roots, cid)
		}
	}
	childrenByID := make(map[string][]string, len(mergedNotes))
	for i := range mergedNotes {
		id := mergedNotes[i].ID
		mergedNotes[i].ParentID = canonicalParent[id]
		mergedNotes[i].ParentUpdatedAt = canonicalParentTS[id]
		candidates := appendUnique(slices.Clone(localMap[id].Children), remoteMap[id].Children)
		for _, cid := range candidates {
			if surviving[cid] && !placed[cid] && canonicalParent[cid] == id {
				placed[cid] = true
				childrenByID[id] = append(childrenByID[id], cid)
			}
		}
	}
	for i := range mergedNotes {
		id := mergedNotes[i].ID
		if !placed[id] {
			placed[id] = true
			if p := canonicalParent[id]; p != "" {
				childrenByID[p] = append(childrenByID[p], id)
			} else {
				roots = append(roots, id)
			}
		}
	}
	for i := range mergedNotes {
		mergedNotes[i].Children = childrenByID[mergedNotes[i].ID]
	}

	if len(mergedDeletedAt) == 0 {
		mergedDeletedAt = nil
	}
	merged.DeletedNoteAt = mergedDeletedAt
	merged.DeletedNotes = slices.DeleteFunc(mergedDeletedLegacy, func(id string) bool {
		return surviving[id]
	})
	if len(merged.DeletedNotes) == 0 {
		merged.DeletedNotes = nil
	}
	merged.Notes = mergedNotes
	merged.Roots = roots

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
