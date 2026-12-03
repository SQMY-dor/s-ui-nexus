#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
yellow='\033[0;33m'
plain='\033[0m'

SUI_REPO="${SUI_REPO:-SQMY-dor/s-ui-nexus}"
cur_dir=$(pwd)

# check root
[[ $EUID -ne 0 ]] && echo -e "${red}Fatal error: ${plain} Please run this script with root privilege \n " && exit 1

# Check OS and set release variable
if [[ -f /etc/os-release ]]; then
    source /etc/os-release
    release=$ID
elif [[ -f /usr/lib/os-release ]]; then
    source /usr/lib/os-release
    release=$ID
else
    echo "Failed to check the system OS, please contact the author!" >&2
    exit 1
fi
echo "The OS release is: $release"

arch() {
    case "$(uname -m)" in
    x86_64 | x64 | amd64) echo 'amd64' ;;
    i*86 | x86) echo '386' ;;
    armv8* | armv8 | arm64 | aarch64) echo 'arm64' ;;
    armv7* | armv7 | arm) echo 'armv7' ;;
    armv6* | armv6) echo 'armv6' ;;
    armv5* | armv5) echo 'armv5' ;;
    s390x) echo 's390x' ;;
    *) echo -e "${red}Unsupported CPU architecture! ${plain}" >&2 && exit 1 ;;
    esac
}

ARCH="$(arch)" || exit 1
echo "arch: ${ARCH}"

download_file() {
    local url="$1"
    local dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --tlsv1.2 -o "$dest" "$url"
    else
        wget --https-only -q -O "$dest" "$url"
    fi
}

install_base() {
    case "${release}" in
    centos | almalinux | rocky | oracle)
        yum -y update && yum install -y -q wget curl tar tzdata ca-certificates
        ;;
    fedora | rhel)
        dnf -y update && dnf install -y -q wget curl tar tzdata ca-certificates
        ;;
    arch | manjaro | parch)
        pacman -Syu --noconfirm wget curl tar tzdata ca-certificates
        ;;
    opensuse-tumbleweed | opensuse-leap)
        zypper refresh && zypper -q install -y wget curl tar timezone ca-certificates
        ;;
    *)
        apt-get update && apt-get install -y -q wget curl tar tzdata ca-certificates
        ;;
    esac
}

config_after_install() {
    echo -e "${yellow}Migration... ${plain}"
    /usr/local/s-ui-next/sui migrate

    echo -e "${yellow}Install/update finished! For security it's recommended to modify panel settings ${plain}"
    read -r -p "Do you want to continue with the modification [y/n]? " config_confirm
    if [[ "${config_confirm}" == "y" || "${config_confirm}" == "Y" ]]; then
        echo -e "Enter the ${yellow}panel port${plain} (leave blank for existing/default value):"
        read -r config_port
        echo -e "Enter the ${yellow}panel path${plain} (leave blank for existing/default value):"
        read -r config_path

        # Sub configuration
        echo -e "Enter the ${yellow}subscription port${plain} (leave blank for existing/default value):"
        read -r config_subPort
        echo -e "Enter the ${yellow}subscription path${plain} (leave blank for existing/default value):"
        read -r config_subPath

        # Set configs
        echo -e "${yellow}Initializing, please wait...${plain}"
        params=()
        [[ -n "$config_port" ]] && params+=(-port "$config_port")
        [[ -n "$config_path" ]] && params+=(-path "$config_path")
        [[ -n "$config_subPort" ]] && params+=(-subPort "$config_subPort")
        [[ -n "$config_subPath" ]] && params+=(-subPath "$config_subPath")
        if [[ ${#params[@]} -gt 0 ]]; then
            /usr/local/s-ui-next/sui setting "${params[@]}"
        fi

        read -r -p "Do you want to change admin credentials [y/n]? " admin_confirm
        if [[ "${admin_confirm}" == "y" || "${admin_confirm}" == "Y" ]]; then
            # First admin credentials
            read -r -p "Please set up your username: " config_account
            read -rs -p "Please set up your password: " config_password
            echo ""

            if [[ -z "${config_account}" || -z "${config_password}" ]]; then
                echo -e "${red}Username and password cannot be empty; skipping credential update.${plain}"
            else
                echo -e "${yellow}Initializing, please wait...${plain}"
                /usr/local/s-ui-next/sui admin -username "${config_account}" -password "${config_password}"
            fi
        else
            echo -e "${yellow}Your current admin credentials: ${plain}"
            /usr/local/s-ui-next/sui admin -show
        fi
    else
        echo -e "${red}cancel...${plain}"
        if [[ ! -f "/usr/local/s-ui-next/db/s-ui-next.db" && ! -f "/usr/local/s-ui-next/db/s-ui.db" ]]; then
            local usernameTemp
            local passwordTemp
            usernameTemp="$(tr -dc 'A-Za-z0-9' </dev/urandom | head -c 10)"
            passwordTemp="$(tr -dc 'A-Za-z0-9' </dev/urandom | head -c 16)"
            echo -e "This is a fresh installation; generating random login info for security:"
            echo -e "###############################################"
            echo -e "${green}username: ${usernameTemp}${plain}"
            echo -e "${green}password: ${passwordTemp}${plain}"
            echo -e "###############################################"
            echo -e "${red}If you forget your login info, you can run ${green}s-ui-next${red} for the configuration menu${plain}"
            /usr/local/s-ui-next/sui admin -username "${usernameTemp}" -password "${passwordTemp}"
        else
            echo -e "${red}This is an upgrade; keeping existing settings. If you forgot your login info, run ${green}s-ui-next${red} for the configuration menu${plain}"
        fi
    fi

    if [[ -d "/usr/local/s-ui-next/db" ]]; then
        chmod 700 /usr/local/s-ui-next/db
        chmod 600 /usr/local/s-ui-next/db/*.db 2>/dev/null || true
    fi
}

prepare_services() {
    if [[ -f "/etc/systemd/system/sing-box.service" ]]; then
        echo -e "${yellow}Stopping sing-box service... ${plain}"
        systemctl stop sing-box
        rm -f /usr/local/s-ui-next/bin/sing-box /usr/local/s-ui-next/bin/runSingbox.sh /usr/local/s-ui-next/bin/signal
    fi
    if [[ -e "/usr/local/s-ui-next/bin" ]]; then
        echo -e "###############################################################"
        echo -e "${green}/usr/local/s-ui-next/bin${red} directory still exists!"
        echo -e "Please check the content and delete it manually after migration ${plain}"
        echo -e "###############################################################"
    fi
    systemctl daemon-reload
}

_SUI_WORK_DIR=""
cleanup_work_dir() {
    if [[ -n "${_SUI_WORK_DIR}" && -d "${_SUI_WORK_DIR}" ]]; then
        rm -rf "${_SUI_WORK_DIR}"
        _SUI_WORK_DIR=""
    fi
}
trap cleanup_work_dir EXIT

install_s_ui_next() {
    local work_dir
    work_dir="$(mktemp -d)"
    _SUI_WORK_DIR="$work_dir"

    if [[ $# -eq 0 ]]; then
        last_version=$(curl -fsSL --proto '=https' --tlsv1.2 "https://api.github.com/repos/${SUI_REPO}/releases/latest" | grep '"tag_name":' | sed -E 's/.*"([^"]+)".*/\1/')
        if [[ -z "$last_version" ]]; then
            echo -e "${red}Failed to fetch s-ui-next version from ${SUI_REPO}, possibly due to GitHub API rate limits; please try again later${plain}"
            exit 1
        fi
        echo -e "Got s-ui-next latest version: ${last_version}, beginning the installation..."
    else
        last_version="$1"
        if [[ ! "$last_version" =~ ^[A-Za-z0-9._-]+$ ]]; then
            echo -e "${red}Invalid version tag: ${last_version}${plain}"
            exit 1
        fi
        echo -e "Beginning installation of s-ui-next ${last_version}"
    fi

    local archive="${work_dir}/s-ui-next-linux-${ARCH}.tar.gz"
    local url="https://github.com/${SUI_REPO}/releases/download/${last_version}/s-ui-next-${last_version}-linux-${ARCH}.tar.gz"
    if ! download_file "$url" "$archive"; then
        echo -e "${red}Downloading s-ui-next (${last_version}) from ${url} failed; verify the version and network connectivity.${plain}"
        exit 1
    fi

    if [[ -e /usr/local/s-ui-next/ ]]; then
        systemctl stop s-ui-next || true
    fi

    if ! tar -xzf "$archive" -C "$work_dir"; then
        echo -e "${red}Failed to extract ${archive}${plain}"
        exit 1
    fi

    if [[ ! -f "${work_dir}/s-ui-next/sui" || ! -f "${work_dir}/s-ui-next/s-ui-next.sh" ]]; then
        echo -e "${red}Downloaded archive is missing expected s-ui-next files${plain}"
        exit 1
    fi

    chmod +x "${work_dir}/s-ui-next/sui" "${work_dir}/s-ui-next/s-ui-next.sh"
    cp -f "${work_dir}/s-ui-next/s-ui-next.sh" /usr/bin/s-ui-next
    mkdir -p /usr/local/s-ui-next
    cp -rf "${work_dir}/s-ui-next/." /usr/local/s-ui-next/
    cp -f "${work_dir}/s-ui-next/"*.service /etc/systemd/system/

    config_after_install
    prepare_services

    systemctl enable s-ui-next --now

    echo -e "${green}s-ui-next ${last_version}${plain} installation finished, it is up and running now..."
    echo -e "You may access the Panel with following URL(s):${green}"
    /usr/local/s-ui-next/sui uri
    echo -e "${plain}"
    echo -e ""
    s-ui-next help
}

echo -e "${green}Executing...${plain}"
install_base
install_s_ui_next "$@"
