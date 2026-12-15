package awaken

import (
	"fmt"
	"go-client/global"
	"go-client/pkg/appdata"
	"go-client/pkg/config"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

/*{
	"id": "f",
	"value": "q",
	"protocol": "ssh",
	"command": "xxx"
	"file": {
		"name": "name",
		"content": "content",
	}
}*/

type File struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type Endpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type Token struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

type Asset struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Address  string `json:"address"`
	DBInfo   `json:"info"`
}

type DBInfo struct {
	DBName           string `json:"db_name"`
	UseSsl           string `json:"use_ssl"`
	AllowInvalidCert string `json:"allow_invalid_cert"`
}

type Info struct {
	Version  string `json:"version"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Command  string `json:"command"`
	Asset    `json:"asset"`
	Endpoint `json:"endpoint"`
	Token    `json:"token"`
	File     `json:"file"`
}

type Rouse struct {
	Info
}

func (r *Rouse) getUserName() string {
	username := r.Token.ID
	if r.Protocol == "ssh" || r.Protocol == "sftp" || r.Protocol == "telnet" {
		username = "JMS-" + username
	}
	return username
}

func (r *Rouse) getName() string {
	name, _ := url.QueryUnescape(r.Name)
	replacer := strings.NewReplacer(" ", "", ":", "_", "-", "_")
	return replacer.Replace(name)
}

// reportError 统一处理错误输出：记录日志并输出到 stderr
func reportError(msg string) {
	global.LOG.Error(msg)
	fmt.Fprintf(os.Stderr, "Error: %s\n", msg)
}

// reportErrorf 格式化错误消息并统一处理
func reportErrorf(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	reportError(msg)
}

func runApplication(cmd *exec.Cmd, name string) {
	if err := cmd.Start(); err != nil {
		reportErrorf("Failed to start %s application: %v", name, err)
		return
	}
	if err := cmd.Wait(); err != nil {
		global.LOG.Error(fmt.Sprintf("%s application exited: %v", name, err))
	}
}

const rdpFileRetention = 24 * time.Hour

var generatedRDPFile = regexp.MustCompile(`^osm-rdp-[0-9]+\.rdp$`)

func removeExpiredRDPFiles(dir string) {
	entries, _ := os.ReadDir(dir)
	cutoff := time.Now().Add(-rdpFileRetention)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !generatedRDPFile.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func writeRDPFile(dir, content string) (string, error) {
	file, err := os.CreateTemp(dir, "osm-rdp-*.rdp")
	if err != nil {
		return "", err
	}
	_, writeErr := file.WriteString(content)
	closeErr := file.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(file.Name())
		return "", writeErr
	}
	return file.Name(), nil
}

func applyDBXProtocol(connectMap map[string]string, appName, protocol string) {
	if appName != "dbx" {
		return
	}
	switch protocol {
	case "postgresql":
		connectMap["protocol"] = "postgres"
	case "sqlserver":
		connectMap["protocol"] = "mssql"
	default:
		connectMap["protocol"] = protocol
	}
}

func (r *Rouse) HandleRDP(appConfig *config.AppConfig) {
	dir, err := appdata.Directory()
	if err != nil {
		reportErrorf("Failed to locate RDP configuration directory: %v", err)
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		reportErrorf("Failed to create RDP configuration directory: %v", err)
		return
	}
	removeExpiredRDPFiles(dir)
	filePath, err := writeRDPFile(dir, r.Content)
	if err != nil {
		reportErrorf("Failed to write RDP connection file: %v", err)
		return
	}
	cmd := handleRDP(r, filePath, appConfig)
	if cmd != nil {
		runApplication(cmd, "RDP")
	} else {
		reportError("No RDP application configured or found")
	}
}

func (r *Rouse) HandleVNC(appConfig *config.AppConfig) {
	cmd := handleVNC(r, appConfig)
	if cmd != nil {
		runApplication(cmd, "VNC")
	} else {
		reportError("No VNC application configured or found")
	}
}

func (r *Rouse) HandleSSH(appConfig *config.AppConfig) {
	cmd := handleSSH(r, appConfig)
	if cmd != nil {
		runApplication(cmd, "SSH")
	} else {
		reportError("No SSH application configured or found")
	}
}

func (r *Rouse) HandleDB(appConfig *config.AppConfig) {
	cmd, err := handleDB(r, appConfig)
	if err != nil {
		reportError(err.Error())
	} else if cmd != nil {
		runApplication(cmd, "database")
	}
}

func (r *Rouse) HandleCommand(appConfig *config.AppConfig) {
	cmd := handleCommand(r, appConfig)
	if cmd != nil {
		if err := cmd.Run(); err != nil {
			reportErrorf("Failed to execute command: %v", err)
		}
	} else {
		reportError("No command application configured or found")
	}
}

func (r *Rouse) Run() {
	protocol := r.Protocol
	appConfig := config.GetConf()
	if r.Command == "" {
		switch protocol {
		case "rdp":
			r.HandleRDP(&appConfig)
		case "vnc":
			r.HandleVNC(&appConfig)
		case "ssh", "sftp", "telnet":
			r.HandleSSH(&appConfig)
		case "mysql", "mariadb", "postgresql", "redis", "oracle", "sqlserver", "mongodb":
			r.HandleDB(&appConfig)
		default:
			reportErrorf("Unsupported protocol: %s", protocol)
		}
	} else {
		r.HandleCommand(&appConfig)
	}

}
