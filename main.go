package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/aiwolfdial/aiwolf-nlp-server/matchmaking"
	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/transport"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"gopkg.in/yaml.v2"
)

var (
	version  string
	revision string
	build    string
)

func main() {
	gin.SetMode(gin.ReleaseMode)

	envFile := "./.env"
	if version == "" {
		envFile = "./config/.env"
	}
	// コンテナは環境変数を直接受け取るため、.env が無いことは正常。
	if err := godotenv.Load(envFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("環境変数の読み込みに失敗しました", "path", envFile)
	}

	transport.SetVersion(version, revision, build)

	var (
		configPath    = flag.String("c", "./default.yml", "設定ファイルのパス")
		analyzerMode  = flag.Bool("a", false, "解析モード")
		reductionMode = flag.Bool("r", false, "縮約モード")
		srcConfigPath = flag.String("s", "", "ソース設定ファイルのパス")
		dstConfigPath = flag.String("d", "", "デスティネーション設定ファイルのパス")
		showVersion   = flag.Bool("v", false, "バージョンを表示")
		showHelp      = flag.Bool("h", false, "ヘルプを表示")
	)
	flag.Parse()

	if *showVersion {
		println("version:", transport.Version.Version)
		println("revision:", transport.Version.Revision)
		println("build:", transport.Version.Build)
		os.Exit(0)
	}

	if *showHelp {
		flag.Usage()
		os.Exit(0)
	}

	// 縮約モードは -s と -d だけを使うため、-c の読み込みより先に分岐する。
	if *reductionMode {
		matchmaking.Reduction(*loadConfig(*srcConfigPath), *loadConfig(*dstConfigPath))
		return
	}

	config := loadConfig(*configPath)
	config.ApplyEnvOverrides()

	if *analyzerMode {
		matchmaking.Analyzer(*config)
		return
	}

	server, err := transport.NewServer(*config)
	if err != nil {
		fatal("サーバを作成できません", err)
	}
	if err := server.Run(); err != nil {
		fatal("サーバが異常終了しました", err)
	}
}

func fatal(msg string, err error) {
	slog.Error(msg, "error", err)
	os.Exit(1)
}

func loadConfig(path string) *model.Config {
	config, err := model.LoadFromPath(path)
	if err != nil {
		fatal("設定を読み込めません", fmt.Errorf("%s: %w", path, err))
	}
	// 誤記したキーは黙って無視されるため知らせる。既存の設定が起動できなくならないよう警告に留める。
	if err := checkUnknownKeys(path); err != nil {
		slog.Warn("設定ファイルに解釈できないキーがあります", "path", path, "error", err)
	}
	return config
}

func checkUnknownKeys(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.UnmarshalStrict(data, &model.Config{})
}
