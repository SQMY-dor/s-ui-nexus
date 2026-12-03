package cmd

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/felixbennettio/s-ui-next/cmd/migration"
	"github.com/felixbennettio/s-ui-next/config"
)

func ParseCmd() {
	var showVersion bool
	flag.BoolVar(&showVersion, "v", false, "show version")

	adminCmd := flag.NewFlagSet("admin", flag.ExitOnError)
	settingCmd := flag.NewFlagSet("setting", flag.ExitOnError)

	var username string
	var password string
	var adminShow bool
	var adminReset bool
	var resetMFA bool
	var port int
	var path string
	var subPort int
	var subPath string
	var settingReset bool
	var settingShow bool
	settingCmd.BoolVar(&settingReset, "reset", false, "reset all settings")
	settingCmd.BoolVar(&settingShow, "show", false, "show current settings")
	settingCmd.IntVar(&port, "port", 0, "set panel port")
	settingCmd.StringVar(&path, "path", "", "set panel path")
	settingCmd.IntVar(&subPort, "subPort", 0, "set sub port")
	settingCmd.StringVar(&subPath, "subPath", "", "set sub path")

	adminCmd.BoolVar(&adminShow, "show", false, "show first admin credentials")
	adminCmd.BoolVar(&adminReset, "reset", false, "reset first admin credentials")
	adminCmd.BoolVar(&resetMFA, "reset-mfa", false, "clear TOTP and passkey MFA for the first admin")
	adminCmd.StringVar(&username, "username", "", "set login username")
	adminCmd.StringVar(&password, "password", "", "set login password")

	oldUsage := flag.Usage
	flag.Usage = func() {
		oldUsage()
		fmt.Println()
		fmt.Println("Commands:")
		fmt.Println("    admin          set/reset/show first admin credentials")
		fmt.Println("    uri            Show panel URI")
		fmt.Println("    migrate        migrate form older version")
		fmt.Println("    setting        set/reset/show settings")
		fmt.Println()
		adminCmd.Usage()
		fmt.Println()
		settingCmd.Usage()
	}

	flag.Parse()
	if showVersion {
		fmt.Println("S-UI Next Panel\t", config.GetVersion())
		info, ok := debug.ReadBuildInfo()
		if ok {
			for _, dep := range info.Deps {
				if dep.Path == "github.com/sagernet/sing-box" {
					fmt.Println("Sing-Box\t", dep.Version)
					break
				}
			}
		}
		return
	}

	switch os.Args[1] {
	case "admin":
		err := adminCmd.Parse(os.Args[2:])
		if err != nil {
			fmt.Println(err)
			return
		}
		switch {
		case adminShow:
			showAdmin()
		case adminReset:
			resetAdmin(resetMFA)
		default:
			if username != "" || password != "" {
				updateAdmin(username, password)
			}
			if resetMFA {
				resetAdminMFA()
			}
			showAdmin()
		}

	case "uri":
		getPanelURI()

	case "migrate":
		if err := migration.MigrateDb(); err != nil {
			fmt.Fprintln(os.Stderr, "Migration failed:", err)
			os.Exit(1)
		}

	case "setting":
		err := settingCmd.Parse(os.Args[2:])
		if err != nil {
			fmt.Println(err)
			return
		}
		switch {
		case settingShow:
			showSetting()
		case settingReset:
			resetSetting()
		default:
			updateSetting(port, path, subPort, subPath)
			showSetting()
		}
	default:
		fmt.Println("Invalid subcommands")
		flag.Usage()
	}
}
