package main

import (
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/jackpal/gateway" // 网关IP获取依赖
	"github.com/mdp/qrterminal/v3"
)

// 定义上传进度结构体
type UploadProgress struct {
	TotalSize int64
	Uploaded  int64
}

// 全局进度映射（简单实现，生产环境可优化为更安全的存储）
var progressMap = make(map[string]*UploadProgress)

// 全局变量：存储有效下载文件列表
var downloadFiles []DownloadFile

// DownloadFile 定义下载文件信息结构体
type DownloadFile struct {
	Filename string // 文件名
	AbsPath  string // 绝对路径
	SizeKB   int64  // 文件大小(KB)
}

func main() {
	// 1. 定义命令行选项
	port := flag.Int("port", 8080, "指定HTTP服务端口")
	flag.IntVar(port, "p", 8080, "指定HTTP服务端口（简写）")
	help := flag.Bool("help", false, "显示帮助信息")
	flag.BoolVar(help, "h", false, "显示帮助信息（简写）")

	// 解析命令行选项
	flag.Parse()

	// 2. 如果指定了-h/--help，输出帮助信息并退出
	if *help {
		printHelp()
		return
	}

	// 3. 获取命令行中的文件名参数（flag.Args()返回除选项外的所有参数）
	fileArgs := flag.Args()

	// 4. 获取本机局域网IP（使用新的基于gateway的实现）
	localIP, err := localIPString()
	if err != nil {
		log.Printf("获取本机IP失败: %v，将使用localhost", err)
		localIP = "localhost"
	}

	// 5. 分支逻辑：下载列表模式 / 上传模式
	if len(fileArgs) > 0 {
		// 下载列表模式：验证并处理文件参数
		if err := initDownloadFiles(fileArgs); err != nil {
			log.Fatalf("初始化下载文件失败: %v", err)
		}
		handleDownloadMode(localIP, *port)
	} else {
		// 上传模式：保持原有上传逻辑
		handleUploadMode(localIP, *port)
	}

	// 增加Ctrl+C退出提示
	fmt.Println("====================================")
	fmt.Println("按 Ctrl+C 退出程序")
	fmt.Println("====================================")

	// 6. 启动HTTP服务
	addr := fmt.Sprintf(":%d", *port)
	log.Fatal(http.ListenAndServe(addr, nil))
}

// printHelp 输出帮助信息
func printHelp() {
	helpText := `
文件传输工具 - 支持文件上传和下载的简易HTTP服务

用法:
  %s [选项] [文件1] [文件2] ...

选项:
  -p, --port PORT    指定HTTP服务端口，默认8080
  -h, --help         显示此帮助信息

模式说明:
  1. 上传模式（默认）: 不指定任何文件参数时启动
     示例: %s -p 9090
     功能: 提供文件上传页面，支持多文件上传并显示进度

  2. 下载模式: 指定一个或多个文件作为参数时启动
     示例: %s -p 9090 /path/to/file1.txt /path/to/file2.zip
     功能: 提供文件下载列表页面，支持通过浏览器下载指定文件

使用说明:
  - 启动服务后，可通过终端显示的URL或扫描二维码访问对应页面
  - 上传模式和下载模式可通过页面内的链接互相跳转
  - 按 Ctrl+C 可退出程序
`
	// 获取程序名称
	progName := filepath.Base(os.Args[0])
	// 输出格式化的帮助信息
	fmt.Printf(helpText, progName, progName, progName)
}

// initDownloadFiles 验证文件参数并初始化下载文件列表
func initDownloadFiles(fileArgs []string) error {
	downloadFiles = make([]DownloadFile, 0, len(fileArgs))
	for _, filePath := range fileArgs {
		// 获取绝对路径
		absPath, err := filepath.Abs(filePath)
		if err != nil {
			log.Printf("跳过无效文件 %s: 获取绝对路径失败 - %v", filePath, err)
			continue
		}

		// 验证文件状态
		fileInfo, err := os.Stat(absPath)
		if err != nil {
			log.Printf("跳过无效文件 %s: 文件不存在或无法访问 - %v", filePath, err)
			continue
		}

		// 排除目录
		if fileInfo.IsDir() {
			log.Printf("跳过无效文件 %s: 是目录而非文件", filePath)
			continue
		}

		// 计算文件大小(KB)
		sizeKB := fileInfo.Size() / 1024
		if fileInfo.Size()%1024 != 0 {
			sizeKB += 1
		}

		// 添加到有效下载列表
		downloadFiles = append(downloadFiles, DownloadFile{
			Filename: filepath.Base(absPath),
			AbsPath:  absPath,
			SizeKB:   sizeKB,
		})
	}

	// 检查是否有有效文件
	if len(downloadFiles) == 0 {
		return fmt.Errorf("未找到任何有效文件")
	}

	return nil
}

// handleDownloadMode 处理下载列表模式
func handleDownloadMode(localIP string, port int) {
	// 构造下载列表页面链接
	downloadListURL := fmt.Sprintf("http://%s:%d", localIP, port)

	// 在终端显示下载列表信息和二维码
	fmt.Println("====================================")
	fmt.Println("文件下载列表服务已启动")
	fmt.Printf("有效下载文件数: %d\n", len(downloadFiles))
	for _, f := range downloadFiles {
		fmt.Printf("  - %s (%d KB) | 路径: %s\n", f.Filename, f.SizeKB, f.AbsPath)
	}
	fmt.Printf("下载列表链接: %s\n", downloadListURL)
	fmt.Println("扫描下方二维码在手机端打开下载列表：")

	// 自定义二维码配置（移除Size配置项）
	const (
		BLACK_WHITE = "▄"
		BLACK_BLACK = " "
		WHITE_BLACK = "▀"
		WHITE_WHITE = "█"
	)
	config := qrterminal.Config{
		Level:          qrterminal.M,
		Writer:         os.Stdout,
		HalfBlocks:     true,
		BlackChar:      BLACK_BLACK,
		WhiteBlackChar: WHITE_BLACK,
		WhiteChar:      WHITE_WHITE,
		BlackWhiteChar: BLACK_WHITE,
		QuietZone:      1, // 增大安静区，提升移动端扫码成功率
		// 移除 Size 配置，使用默认值
	}
	qrterminal.GenerateWithConfig(downloadListURL, config)
	// 注册下载相关路由
	http.HandleFunc("/", downloadListHandler)     // 下载列表页面
	http.HandleFunc("/download", downloadHandler) // 具体文件下载
	http.HandleFunc("/upload-page", indexHandler) // 上传页面路由
}

// handleUploadMode 处理文件上传模式（原有逻辑）
func handleUploadMode(localIP string, port int) {
	// 构造上传服务访问链接
	accessURL := fmt.Sprintf("http://%s:%d", localIP, port)

	// 在终端显示上传信息和二维码
	fmt.Println("====================================")
	fmt.Printf("文件上传服务已启动，访问地址: %s\n", accessURL)
	fmt.Println("扫描下方二维码在手机端打开上传页面：")

	// 自定义二维码配置（移除Size配置项）
	const (
		BLACK_WHITE = "▄"
		BLACK_BLACK = " "
		WHITE_BLACK = "▀"
		WHITE_WHITE = "█"
	)
	config := qrterminal.Config{
		Level:          qrterminal.M,
		Writer:         os.Stdout,
		HalfBlocks:     true,
		BlackChar:      BLACK_BLACK,
		WhiteBlackChar: WHITE_BLACK,
		WhiteChar:      WHITE_WHITE,
		BlackWhiteChar: BLACK_WHITE,
		QuietZone:      1, // 增大安静区
		// 移除 Size 配置，使用默认值
	}
	qrterminal.GenerateWithConfig(accessURL, config)
	// 注册上传相关路由
	http.HandleFunc("/", indexHandler)
	http.HandleFunc("/upload", uploadHandler)
	http.HandleFunc("/progress", progressHandler)
	http.HandleFunc("/download-page", downloadListHandler) // 下载列表页面路由
}

// downloadListHandler 下载列表页面处理器（增加跳转链接）
func downloadListHandler(w http.ResponseWriter, r *http.Request) {
	// 构建下载列表页面HTML（优化表头样式+表格占满宽度+文件名折行）
	htmlTemplate := `
<!DOCTYPE html>
<html lang="zh-CN">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=no">
    <title>文件下载列表</title>
    <style>
        * {
            margin: 0;
            padding: 0;
            box-sizing: border-box;
        }
        body { 
            max-width: 100vw;
            min-height: 100vh;
            margin: 0 auto;
            padding: 2rem 5vw; 
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Arial, sans-serif;
            background-color: #f8f9fa;
            display: flex;
            flex-direction: column;
        }
        h1 { 
            color: #333; 
            text-align: center; 
            font-size: 1.8rem;
            margin-bottom: 2rem;
            font-weight: 600;
        }
        .file-list { 
            margin-top: 2rem; 
            border-collapse: collapse; 
            width: 100%; /* 表格宽度100% */
            table-layout: fixed; /* 固定表格布局，让列宽均匀分配 */
            background: white;
            border-radius: 0.5rem;
            overflow: hidden;
            box-shadow: 0 0.1rem 0.3rem rgba(0,0,0,0.1);
            flex: 1;
        }
        /* 三列均匀分配宽度 */
        .file-list th:nth-child(1),
        .file-list td:nth-child(1) {
            width: 40%; /* 文件名列占40% */
            word-wrap: break-word; /* 允许长单词折行 */
            word-break: break-all; /* 强制折行，包括连续字母/数字 */
        }
        .file-list th:nth-child(2),
        .file-list td:nth-child(2) {
            width: 30%; /* 文件大小列占30% */
            white-space: nowrap; /* 大小列不折行 */
        }
        .file-list th:nth-child(3),
        .file-list td:nth-child(3) {
            width: 30%; /* 操作列占30% */
            white-space: nowrap; /* 操作列不折行 */
        }
        .file-list th { 
            background-color: #4285f4; 
            color: white;
            font-weight: 600;
            font-size: 1.05rem;
            border-bottom: 1px solid #eee; 
            padding: 1.2rem 1rem; 
            text-align: center;
            white-space: nowrap; /* 表头文字不换行 */
        }
        .file-list td { 
            border-bottom: 1px solid #eee; 
            padding: 1rem; 
            text-align: center;
            font-size: 1rem;
            /* 移除省略号相关样式，允许折行 */
        }
        .file-list tr:last-child td {
            border-bottom: none;
        }
        .download-btn { 
            background: #4285f4; 
            color: white; 
            padding: 0.6rem 1.2rem; 
            text-decoration: none; 
            border-radius: 0.4rem; 
            font-size: 0.9rem;
            display: inline-block;
            width: 100%;
            text-align: center;
            transition: background 0.2s ease;
        }
        .download-btn:hover { 
            background: #3367d6; 
        }
        /* 跳转链接样式 */
        .nav-link {
            margin-top: 2rem;
            text-align: center;
            padding: 1rem 0;
        }
        .nav-link a {
            color: #4285f4;
            text-decoration: none;
            font-size: 1rem;
            padding: 0.8rem 1.5rem;
            border: 1px solid #4285f4;
            border-radius: 0.4rem;
            transition: all 0.2s ease;
        }
        .nav-link a:hover {
            background: #4285f4;
            color: white;
        }
        /* 移动端适配 */
        @media (max-width: 768px) {
            body {
                padding: 1rem 3vw;
            }
            h1 {
                font-size: 1.5rem;
                margin-bottom: 1.5rem;
            }
            .file-list {
                display: block;
                overflow-x: auto;
                table-layout: fixed; /* 移动端保持固定布局 */
            }
            .file-list th {
                padding: 1rem 0.5rem;
                font-size: 0.95rem;
                text-align: center;
            }
            .file-list td {
                padding: 0.8rem 0.5rem;
                font-size: 0.9rem;
                text-align: center;
            }
            /* 移动端文件名也允许折行 */
            .file-list td:nth-child(1) {
                word-wrap: break-word;
                word-break: break-all;
            }
            .download-btn {
                padding: 0.5rem 0.8rem;
                font-size: 0.85rem;
            }
            .nav-link a {
                font-size: 0.9rem;
                padding: 0.7rem 1.2rem;
                width: 100%;
                display: inline-block;
            }
        }
    </style>
</head>
<body>
    <h1>文件下载列表</h1>
    <table class="file-list">
        <tr>
            <th>文件名</th>
            <th>文件大小 (KB)</th>
            <th>操作</th>
        </tr>
        {{range .}}
        <tr>
            <td>{{.Filename}}</td>
            <td>{{.SizeKB}}</td>
            <td><a href="/download?file={{.Filename}}" class="download-btn" download>下载</a></td>
        </tr>
        {{end}}
    </table>
    <!-- 增加跳转到上传页面的链接 -->
    <div class="nav-link">
        <a href="/upload-page">前往文件上传页面</a>
    </div>
</body>
</html>
	`

	// 解析并执行模板
	tmpl, err := template.New("downloadList").Parse(htmlTemplate)
	if err != nil {
		http.Error(w, fmt.Sprintf("解析模板失败: %v", err), http.StatusInternalServerError)
		return
	}

	// 将下载文件列表传入模板
	if err := tmpl.Execute(w, downloadFiles); err != nil {
		http.Error(w, fmt.Sprintf("渲染页面失败: %v", err), http.StatusInternalServerError)
		return
	}
}

// downloadHandler 文件下载处理器
func downloadHandler(w http.ResponseWriter, r *http.Request) {
	// 获取要下载的文件名
	filename := r.URL.Query().Get("file")
	if filename == "" {
		http.Error(w, "缺少file参数", http.StatusBadRequest)
		return
	}

	// 查找对应的文件
	var targetFile DownloadFile
	found := false
	for _, f := range downloadFiles {
		if f.Filename == filename {
			targetFile = f
			found = true
			break
		}
	}

	if !found {
		http.Error(w, "文件不存在", http.StatusNotFound)
		return
	}

	// 设置下载响应头
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", targetFile.Filename))
	w.Header().Set("Content-Type", "application/octet-stream")
	// 增加移动端下载优化头
	w.Header().Set("Content-Transfer-Encoding", "binary")
	w.Header().Set("Cache-Control", "no-cache")

	// 打开文件并写入响应
	file, err := os.Open(targetFile.AbsPath)
	if err != nil {
		http.Error(w, fmt.Sprintf("打开文件失败: %v", err), http.StatusInternalServerError)
		return
	}
	defer file.Close()

	// 复制文件内容到响应
	_, err = io.Copy(w, file)
	if err != nil {
		http.Error(w, fmt.Sprintf("文件下载失败: %v", err), http.StatusInternalServerError)
		return
	}
}

// -------------------------- 新的IP获取函数 --------------------------
// localIPString adds error return value to expose internal errors to upper layer processing
// Return values: localIP(string), error
func localIPString() (string, error) {
	// Discover the default gateway's IP address
	gwIP, err := gateway.DiscoverGateway()
	if err != nil {
		// No longer directly Fatal, but return error for upper layer processing
		return "", fmt.Errorf("failed to discover gateway: %w", err)
	}

	// Find the local IP address associated with the interface that connects to the gateway
	localIP, err := getLocalIPForGateway(gwIP)
	if err != nil {
		return "", fmt.Errorf("failed to find local IP for gateway: %w", err)
	}

	// Additional validation: prevent returning nil IP
	if localIP == nil {
		return "", fmt.Errorf("local IP address is nil")
	}

	return localIP.String(), nil
}

// getLocalIPForGateway finds the local IP that is in the same subnet as the gateway IP
func getLocalIPForGateway(gwIP net.IP) (net.IP, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve network interfaces: %w", err)
	}

	for _, iface := range interfaces {
		// Skip disabled network cards
		if iface.Flags&net.FlagUp == 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			// Record warning for single network card address acquisition failure, do not interrupt overall process
			log.Printf("Warning: failed to get addresses for interface %s: %v", iface.Name, err)
			continue
		}

		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}

			// Only keep IPv4 addresses, and filter loopback/non-global unicast addresses
			ipv4 := ipnet.IP.To4()
			if ipv4 == nil || !ipv4.IsGlobalUnicast() || ipv4.IsLoopback() {
				continue
			}

			// Check if the gateway is in the subnet of the current network card
			if ipnet.Contains(gwIP) {
				return ipv4, nil
			}
		}
	}

	return nil, fmt.Errorf("no local IPv4 address found in the same subnet as gateway %s", gwIP.String())
}

// -------------------------- 注释掉原有IP获取函数 --------------------------
/*
// getLocalIP 获取本机局域网IP地址
func getLocalIP() (string, error) {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "", err
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP.String(), nil
}
*/

// -------------------------- 上传相关函数 --------------------------
// 根路由处理器：返回上传页面（增加下载页面跳转链接）
func indexHandler(w http.ResponseWriter, r *http.Request) {
	html := `
<!DOCTYPE html>
<html lang="zh-CN">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=no">
    <title>多文件上传（带进度）</title>
    <style>
        * {
            margin: 0;
            padding: 0;
            box-sizing: border-box;
        }
        body { 
            max-width: 100vw;
            min-height: 100vh;
            margin: 0 auto;
            padding: 2rem 5vw; 
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Arial, sans-serif;
            background-color: #f8f9fa;
            display: flex;
            flex-direction: column;
            align-items: center; /* 让内容居中 */
        }
        h1 { 
            color: #333; 
            text-align: center; 
            font-size: 1.8rem;
            margin-bottom: 2rem;
            font-weight: 600;
            width: 100%; /* 标题占满宽度 */
        }
        .upload-container { 
            border: 2px dashed #ccc; 
            padding: 1rem; /* 最小内边距 */
            text-align: center; 
            border-radius: 0.8rem;
            background: white;
            box-shadow: 0 0.1rem 0.3rem rgba(0,0,0,0.1);
            margin-bottom: 2rem;
            display: inline-block; /* 自适应内容宽度 */
            width: 100%;
            max-width: 22rem; /* 限制最大宽度 */
        }
        #file-input { display: none; }
        .select-btn { 
            background: #4285f4; 
            color: white; 
            padding: 1rem 2rem; 
            border: none; 
            border-radius: 0.4rem; 
            cursor: pointer; 
            font-size: 1rem;
            width: 100%;
            transition: background 0.2s ease;
        }
        .upload-btn { 
            background: #0f9d58; 
            color: white; 
            padding: 1rem 2rem; 
            border: none; 
            border-radius: 0.4rem; 
            cursor: pointer; 
            font-size: 1rem; 
            margin-top: 1.5rem; 
            display: none;
            width: 100%;
            transition: background 0.2s ease;
        }
        .select-btn:hover { background: #3367d6; }
        .upload-btn:hover { background: #0d864b; }
        .progress-item { 
            margin: 1rem 0; 
            padding: 1rem; 
            border: 1px solid #eee; 
            border-radius: 0.4rem;
            background: white;
            box-shadow: 0 0.1rem 0.2rem rgba(0,0,0,0.05);
        }
        .progress-bar { 
            height: 1.2rem; 
            background: #eee; 
            border-radius: 0.6rem; 
            overflow: hidden; 
            margin-top: 0.5rem;
        }
        .progress-fill { 
            height: 100%; 
            background: #4285f4; 
            width: 0%; 
            transition: width 0.3s ease;
        }
        #file-list { 
            margin-top: 1.5rem; 
            text-align: left; 
            width: 100%;
            max-width: 22rem; /* 和上传容器对齐 */
        }
        /* 跳转链接样式 */
        .nav-link {
            margin-top: 2rem;
            text-align: center;
            padding: 1rem 0;
            width: 100%;
            max-width: 22rem; /* 和上传容器对齐 */
        }
        .nav-link a {
            color: #4285f4;
            text-decoration: none;
            font-size: 1rem;
            padding: 0.8rem 1.5rem;
            border: 1px solid #4285f4;
            border-radius: 0.4rem;
            transition: all 0.2s ease;
            display: inline-block;
            width: 100%;
        }
        .nav-link a:hover {
            background: #4285f4;
            color: white;
        }

        /* 移动端适配 */
        @media (max-width: 768px) {
            body {
                padding: 1rem 3vw;
            }
            h1 {
                font-size: 1.5rem;
                margin-bottom: 1.5rem;
            }
            .upload-container {
                padding: 0.8rem;
                max-width: 100%; /* 移动端占满宽度 */
            }
            .select-btn, .upload-btn {
                padding: 0.9rem 1.5rem;
                font-size: 0.9rem;
            }
            .progress-item {
                padding: 0.8rem;
                margin: 0.8rem 0;
            }
            .progress-bar {
                height: 1rem;
            }
            #file-list {
                max-width: 100%; /* 移动端占满宽度 */
            }
            .nav-link {
                max-width: 100%; /* 移动端占满宽度 */
            }
        }
    </style>
</head>
<body>
    <h1>多文件上传</h1>
    <div class="upload-container">
        <button class="select-btn" onclick="document.getElementById('file-input').click()">选择文件</button>
        <input type="file" id="file-input" multiple>
        <button class="upload-btn" id="upload-btn" onclick="uploadFiles()">开始上传</button>
    </div>
    <div id="file-list"></div>
    <!-- 增加跳转到下载页面的链接 -->
    <div class="nav-link">
        <a href="/download-page">前往文件下载列表页面</a>
    </div>

    <script>
        let files = [];
        const fileInput = document.getElementById('file-input');
        const uploadBtn = document.getElementById('upload-btn');
        const fileList = document.getElementById('file-list');

        fileInput.addEventListener('change', function(e) {
            files = Array.from(e.target.files);
            if (files.length === 0) return;
            
            uploadBtn.style.display = 'inline-block';
            fileList.innerHTML = '';
            
            files.forEach((file, index) => {
                const item = document.createElement('div');
                item.className = 'progress-item';
                item.innerHTML = ` + "`" + `
                    <div>${file.name} (${formatSize(file.size)})</div>
                    <div class="progress-bar">
                        <div class="progress-fill" id="progress-${index}"></div>
                    </div>
                    <div id="progress-text-${index}">0%</div>
                ` + "`" + `;
                fileList.appendChild(item);
            });
        });

        function formatSize(bytes) {
            if (bytes < 1024) return bytes + ' B';
            if (bytes < 1048576) return (bytes / 1024).toFixed(1) + ' KB';
            return (bytes / 1048576).toFixed(1) + ' MB';
        }

        function uploadFiles() {
            // 移动端友好提示
            if (!navigator.onLine) {
                alert('网络已断开，请检查网络连接后重试');
                return;
            }
            
            files.forEach((file, index) => {
                const formData = new FormData();
                formData.append('file', file);
                
                const uploadId = Math.random().toString(36).substring(2, 15);
                
                const xhr = new XMLHttpRequest();
                xhr.open('POST', '/upload?uploadId=' + uploadId, true);
                
                // 移动端超时处理
                xhr.timeout = 300000; // 5分钟超时
                xhr.ontimeout = function() {
                    updateProgress(index, 0, '上传超时');
                };
                
                xhr.upload.addEventListener('progress', function(e) {
                    if (e.lengthComputable) {
                        const percent = (e.loaded / e.total) * 100;
                        updateProgress(index, percent);
                    }
                });

                xhr.onload = function() {
                    if (xhr.status === 200) {
                        updateProgress(index, 100, '上传完成');
                    } else {
                        updateProgress(index, 0, '上传失败');
                    }
                };

                xhr.onerror = function() {
                    updateProgress(index, 0, '上传失败（网络错误）');
                };

                xhr.send(formData);
            });
            
            // 上传后重置按钮状态（移动端体验优化）
            uploadBtn.style.display = 'none';
            fileInput.value = '';
        }

        function updateProgress(index, percent, text = '') {
            const fill = document.getElementById('progress-' + index);
            const textEl = document.getElementById('progress-text-' + index);
            fill.style.width = percent + '%';
            textEl.textContent = text || Math.round(percent) + '%';
            
            // 移动端视觉反馈
            if (text.includes('失败')) {
                fill.style.backgroundColor = '#ea4335';
            } else if (text.includes('完成')) {
                fill.style.backgroundColor = '#0f9d58';
            }
        }
    </script>
</body>
</html>
	`
	tmpl, err := template.New("index").Parse(html)
	if err != nil {
		http.Error(w, fmt.Sprintf("解析模板失败: %v", err), http.StatusInternalServerError)
		return
	}
	tmpl.Execute(w, nil)
}

// 文件上传处理器
func uploadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "仅支持POST方法", http.StatusMethodNotAllowed)
		return
	}

	uploadId := r.URL.Query().Get("uploadId")
	if uploadId == "" {
		http.Error(w, "缺少uploadId参数", http.StatusBadRequest)
		return
	}

	err := r.ParseMultipartForm(10 << 20) // 10MB
	if err != nil {
		http.Error(w, fmt.Sprintf("解析表单失败: %v", err), http.StatusBadRequest)
		return
	}

	file, fileHeader, err := r.FormFile("file")
	if err != nil {
		http.Error(w, fmt.Sprintf("获取文件失败: %v", err), http.StatusBadRequest)
		return
	}
	defer file.Close()

	progress := &UploadProgress{
		TotalSize: fileHeader.Size,
		Uploaded:  0,
	}
	progressMap[uploadId] = progress

	filename := filepath.Base(fileHeader.Filename)
	savePath := filename
	outFile, err := os.Create(savePath)
	if err != nil {
		http.Error(w, fmt.Sprintf("创建文件失败: %v", err), http.StatusInternalServerError)
		return
	}
	defer outFile.Close()

	progressReader := &ProgressReader{
		Reader:   file,
		Progress: progress,
	}

	_, err = io.Copy(outFile, progressReader)
	if err != nil {
		http.Error(w, fmt.Sprintf("保存文件失败: %v", err), http.StatusInternalServerError)
		return
	}

	delete(progressMap, uploadId)

	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "文件上传成功: %s（存储路径：%s）", filename, savePath)
}

// 进度查询处理器
func progressHandler(w http.ResponseWriter, r *http.Request) {
	uploadId := r.URL.Query().Get("uploadId")
	if uploadId == "" {
		http.Error(w, "缺少uploadId参数", http.StatusBadRequest)
		return
	}

	progress, exists := progressMap[uploadId]
	if !exists {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"total":0,"uploaded":0}`)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"total":%d,"uploaded":%d}`, progress.TotalSize, atomic.LoadInt64(&progress.Uploaded))
}

// ProgressReader 包装io.Reader，用于跟踪读取进度
type ProgressReader struct {
	Reader   io.Reader
	Progress *UploadProgress
}

// Read 实现io.Reader接口，读取数据并更新进度
func (pr *ProgressReader) Read(p []byte) (n int, err error) {
	n, err = pr.Reader.Read(p)
	atomic.AddInt64(&pr.Progress.Uploaded, int64(n))
	return
}
