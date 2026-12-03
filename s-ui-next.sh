#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
yellow='\033[0;33m'
plain='\033[0m'

SUI_REPO="${SUI_REPO:-SQMY-dor/s-ui-nexus}"

function LOGD() {
    echo -e "${yellow}[DEG] $* ${plain}"
}

function LOGE() {
    echo -e "${red}[ERR] $* ${plain}"
}

function LOGI() {
    echo -e "${green}[INF] $* ${plain}"
}

[[ $EUID -ne 0 ]] && LOGE "ERROR: You must be root to run this script! \n" && exit 1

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

download_file() {
    local url="$1"
    local dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --tlsv1.2 -o "$dest" "$url"
    else
        wget --https-only -q -O "$dest" "$url"
    fi
}

valid_domain() {
    local d="$1"
    [[ -n "$d" && "$d" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ && "$d" != *".."* ]]
}

confirm() {
    if [[ $# -gt 1 ]]; then
        echo && read -r -p "$1 [Default $2]: " temp
        if [[ -z "${temp}" ]]; then
            temp="$2"
        fi
    else
        read -r -p "$1 [y/n]: " temp
    fi
    if [[ "${temp}" == "y" || "${temp}" == "Y" ]]; then
        return 0
    else
        return 1
    fi
}

confirm_restart() {
    confirm "Restart the ${1} service" "y"
    if [[ $? -eq 0 ]]; then
        restart "$1"
    else
        show_menu
    fi
}

before_show_menu() {
    echo && echo -n -e "${yellow}Press enter to return to the main menu: ${plain}" && read -r temp
    show_menu
}

run_remote_install() {
    local version="${1:-}"
    local tmp_script
    tmp_script="$(mktemp)"
    local url="https://raw.githubusercontent.com/${SUI_REPO}/main/install.sh"
    if ! download_file "$url" "$tmp_script" || [[ ! -s "$tmp_script" ]]; then
        rm -f "$tmp_script"
        LOGE "Failed to download installer from ${url}"
        return 1
    fi
    local rc=0
    if [[ -n "$version" ]]; then
        bash "$tmp_script" "$version" || rc=$?
    else
        bash "$tmp_script" || rc=$?
    fi
    rm -f "$tmp_script"
    return "$rc"
}

install() {
    if run_remote_install; then
        if [[ $# -eq 0 ]]; then
            start s-ui-next
        else
            start s-ui-next 0
        fi
    elif [[ $# -eq 0 ]]; then
        before_show_menu
    fi
}

update() {
    confirm "This function will forcefully reinstall the latest version, and the data will not be lost. Do you want to continue?" "n"
    if [[ $? -ne 0 ]]; then
        LOGE "Cancelled"
        if [[ $# -eq 0 ]]; then
            before_show_menu
        fi
        return 0
    fi
    if run_remote_install; then
        LOGI "Update is complete, Panel has automatically restarted"
        exit 0
    fi
    if [[ $# -eq 0 ]]; then
        before_show_menu
    fi
}

custom_version() {
    echo "Enter the panel version (like v1.4.2):"
    read -r panel_version

    if [[ -z "$panel_version" ]]; then
        LOGE "Panel version cannot be empty."
        before_show_menu
        return 1
    fi
    if [[ ! "$panel_version" =~ ^[A-Za-z0-9._-]+$ ]]; then
        LOGE "Invalid panel version format: ${panel_version}"
        before_show_menu
        return 1
    fi

    echo "Downloading and installing panel version ${panel_version}..."
    if run_remote_install "$panel_version"; then
        LOGI "Panel version ${panel_version} installed successfully."
        exit 0
    fi
    before_show_menu
}

uninstall() {
    confirm "Are you sure you want to uninstall the panel?" "n"
    if [[ $? -ne 0 ]]; then
        if [[ $# -eq 0 ]]; then
            show_menu
        fi
        return 0
    fi
    systemctl stop s-ui-next || true
    systemctl disable s-ui-next || true
    rm -f /etc/systemd/system/s-ui-next.service
    systemctl daemon-reload
    systemctl reset-failed || true
    rm -rf /etc/s-ui-next/
    rm -rf /usr/local/s-ui-next/

    echo ""
    echo -e "Uninstalled Successfully. If you want to remove this script, after exiting run ${green}rm -f /usr/bin/s-ui-next${plain} to delete it."
    echo ""

    if [[ $# -eq 0 ]]; then
        before_show_menu
    fi
}

reset_admin() {
    echo "It is not recommended to set admin's credentials to default!"
    confirm "Are you sure you want to reset admin's credentials to default ?" "n"
    if [[ $? -eq 0 ]]; then
        /usr/local/s-ui-next/sui admin -reset
    fi
    before_show_menu
}

set_admin() {
    echo "Configure administrator credentials:"
    read -r -p "Please set up your username: " config_account
    read -rs -p "Please set up your password: " config_password
    echo ""
    if [[ -z "${config_account}" || -z "${config_password}" ]]; then
        LOGE "Username and password cannot be empty."
    else
        /usr/local/s-ui-next/sui admin -username "${config_account}" -password "${config_password}"
    fi
    before_show_menu
}

view_admin() {
    /usr/local/s-ui-next/sui admin -show
    before_show_menu
}

reset_setting() {
    confirm "Are you sure you want to reset settings to default ?" "n"
    if [[ $? -eq 0 ]]; then
        /usr/local/s-ui-next/sui setting -reset
    fi
    before_show_menu
}

set_setting() {
    echo -e "Enter the ${yellow}panel port${plain} (leave blank for existing/default value):"
    read -r config_port
    echo -e "Enter the ${yellow}panel path${plain} (leave blank for existing/default value):"
    read -r config_path

    echo -e "Enter the ${yellow}subscription port${plain} (leave blank for existing/default value):"
    read -r config_subPort
    echo -e "Enter the ${yellow}subscription path${plain} (leave blank for existing/default value):"
    read -r config_subPath

    echo -e "${yellow}Initializing, please wait...${plain}"
    params=()
    [[ -n "$config_port" ]] && params+=(-port "$config_port")
    [[ -n "$config_path" ]] && params+=(-path "$config_path")
    [[ -n "$config_subPort" ]] && params+=(-subPort "$config_subPort")
    [[ -n "$config_subPath" ]] && params+=(-subPath "$config_subPath")
    if [[ ${#params[@]} -gt 0 ]]; then
        /usr/local/s-ui-next/sui setting "${params[@]}"
    else
        LOGI "No changes provided."
    fi
    before_show_menu
}

view_setting() {
    /usr/local/s-ui-next/sui setting -show
    view_uri
    before_show_menu
}

view_uri() {
    local info
    if ! info=$(/usr/local/s-ui-next/sui uri); then
        LOGE "Get current uri error"
        return 1
    fi
    LOGI "You may access the Panel with following URL(s):"
    echo -e "${green}${info}${plain}"
}

start() {
    check_status "$1"
    if [[ $? -eq 0 ]]; then
        echo ""
        LOGI "${1} is running, No need to start again, If you need to restart, please select restart"
    else
        systemctl start "$1"
        sleep 2
        check_status "$1"
        if [[ $? -eq 0 ]]; then
            LOGI "${1} Started Successfully"
        else
            LOGE "Failed to start ${1}, Probably because it takes longer than two seconds to start, Please check the log information later"
        fi
    fi

    if [[ $# -eq 1 ]]; then
        before_show_menu
    fi
}

stop() {
    check_status "$1"
    if [[ $? -eq 1 ]]; then
        echo ""
        LOGI "${1} stopped, No need to stop again!"
    else
        systemctl stop "$1"
        sleep 2
        check_status "$1"
        if [[ $? -eq 1 ]]; then
            LOGI "${1} stopped successfully"
        else
            LOGE "Failed to stop ${1}, Probably because the stop time exceeds two seconds, Please check the log information later"
        fi
    fi

    if [[ $# -eq 1 ]]; then
        before_show_menu
    fi
}

restart() {
    systemctl restart "$1"
    sleep 2
    check_status "$1"
    if [[ $? -eq 0 ]]; then
        LOGI "${1} Restarted successfully"
    else
        LOGE "Failed to restart ${1}, Probably because it takes longer than two seconds to start, Please check the log information later"
    fi
    if [[ $# -eq 1 ]]; then
        before_show_menu
    fi
}

status() {
    systemctl status "${1:-s-ui-next}" -l
    if [[ $# -le 1 ]]; then
        before_show_menu
    fi
}

enable() {
    systemctl enable "$1"
    if [[ $? -eq 0 ]]; then
        LOGI "Set ${1} to boot automatically on startup successfully"
    else
        LOGE "Failed to set ${1} Autostart"
    fi

    if [[ $# -eq 1 ]]; then
        before_show_menu
    fi
}

disable() {
    systemctl disable "$1"
    if [[ $? -eq 0 ]]; then
        LOGI "Autostart ${1} Cancelled successfully"
    else
        LOGE "Failed to cancel ${1} autostart"
    fi

    if [[ $# -eq 1 ]]; then
        before_show_menu
    fi
}

show_log() {
    journalctl -u "${1}.service" -e --no-pager -f
    if [[ $# -eq 1 ]]; then
        before_show_menu
    fi
}

update_shell() {
    local tmp_script
    tmp_script="$(mktemp)"
    local url="https://raw.githubusercontent.com/${SUI_REPO}/main/s-ui-next.sh"
    if ! download_file "$url" "$tmp_script" || [[ ! -s "$tmp_script" ]] || ! head -n 1 "$tmp_script" | grep -q '^#!/bin/bash'; then
        rm -f "$tmp_script"
        echo ""
        LOGE "Failed to download valid management script from ${url}"
        before_show_menu
        return 1
    fi
    chmod +x "$tmp_script"
    mv -f "$tmp_script" /usr/bin/s-ui-next
    LOGI "Upgrade script succeeded, Please rerun the script" && exit 0
}

check_status() {
    if [[ ! -f "/etc/systemd/system/${1}.service" ]]; then
        return 2
    fi
    local temp
    temp=$(systemctl is-active "$1" 2>/dev/null)
    if [[ "${temp}" == "active" ]]; then
        return 0
    else
        return 1
    fi
}

check_enabled() {
    local temp
    temp=$(systemctl is-enabled "$1" 2>/dev/null)
    if [[ "${temp}" == "enabled" ]]; then
        return 0
    else
        return 1
    fi
}

check_uninstall() {
    check_status s-ui-next
    if [[ $? -ne 2 ]]; then
        echo ""
        LOGE "Panel is already installed, Please do not reinstall"
        if [[ $# -eq 0 ]]; then
            before_show_menu
        fi
        return 1
    else
        return 0
    fi
}

check_install() {
    check_status s-ui-next
    if [[ $? -eq 2 ]]; then
        echo ""
        LOGE "Please install the panel first"
        if [[ $# -eq 0 ]]; then
            before_show_menu
        fi
        return 1
    else
        return 0
    fi
}

show_status() {
    check_status "$1"
    case $? in
    0)
        echo -e "${1} state: ${green}Running${plain}"
        show_enable_status "$1"
        ;;
    1)
        echo -e "${1} state: ${yellow}Not Running${plain}"
        show_enable_status "$1"
        ;;
    2)
        echo -e "${1} state: ${red}Not Installed${plain}"
        ;;
    esac
}

show_enable_status() {
    check_enabled "$1"
    if [[ $? -eq 0 ]]; then
        echo -e "Start ${1} automatically: ${green}Yes${plain}"
    else
        echo -e "Start ${1} automatically: ${red}No${plain}"
    fi
}

check_s_ui_next_status() {
    if pgrep -x "sui" >/dev/null 2>&1; then
        return 0
    else
        return 1
    fi
}

show_s_ui_next_status() {
    check_s_ui_next_status
    if [[ $? -eq 0 ]]; then
        echo -e "s-ui-next state: ${green}Running${plain}"
    else
        echo -e "s-ui-next state: ${red}Not Running${plain}"
    fi
}

bbr_menu() {
    echo -e "${green}\t1.${plain} Enable BBR"
    echo -e "${green}\t2.${plain} Disable BBR"
    echo -e "${green}\t0.${plain} Back to Main Menu"
    read -r -p "Choose an option: " choice
    case "$choice" in
    0)
        show_menu
        ;;
    1)
        enable_bbr
        before_show_menu
        ;;
    2)
        disable_bbr
        before_show_menu
        ;;
    *)
        echo "Invalid choice"
        before_show_menu
        ;;
    esac
}

disable_bbr() {
    if ! grep -q "net.core.default_qdisc=fq" /etc/sysctl.conf || ! grep -q "net.ipv4.tcp_congestion_control=bbr" /etc/sysctl.conf; then
        echo -e "${yellow}BBR is not currently enabled.${plain}"
        return 0
    fi
    sed -i 's/net.core.default_qdisc=fq/net.core.default_qdisc=pfifo_fast/' /etc/sysctl.conf
    sed -i 's/net.ipv4.tcp_congestion_control=bbr/net.ipv4.tcp_congestion_control=cubic/' /etc/sysctl.conf
    sysctl -p
    if [[ $(sysctl -n net.ipv4.tcp_congestion_control 2>/dev/null) == "cubic" ]]; then
        echo -e "${green}BBR has been replaced with CUBIC successfully.${plain}"
    else
        echo -e "${red}Failed to replace BBR with CUBIC. Please check your system configuration.${plain}"
    fi
}

enable_bbr() {
    if grep -q "net.core.default_qdisc=fq" /etc/sysctl.conf && grep -q "net.ipv4.tcp_congestion_control=bbr" /etc/sysctl.conf; then
        echo -e "${green}BBR is already enabled!${plain}"
        return 0
    fi
    case "${release}" in
    ubuntu | debian | armbian)
        apt-get update && apt-get install -yqq --no-install-recommends ca-certificates
        ;;
    centos | almalinux | rocky | oracle)
        yum -y update && yum -y install ca-certificates
        ;;
    fedora | rhel)
        dnf -y update && dnf -y install ca-certificates
        ;;
    arch | manjaro | parch)
        pacman -Sy --noconfirm ca-certificates
        ;;
    *)
        echo -e "${red}Unsupported operating system. Please check the script and install the necessary packages manually.${plain}\n"
        return 1
        ;;
    esac
    echo "net.core.default_qdisc=fq" | tee -a /etc/sysctl.conf
    echo "net.ipv4.tcp_congestion_control=bbr" | tee -a /etc/sysctl.conf
    sysctl -p
    if [[ $(sysctl -n net.ipv4.tcp_congestion_control 2>/dev/null) == "bbr" ]]; then
        echo -e "${green}BBR has been enabled successfully.${plain}"
    else
        echo -e "${red}Failed to enable BBR. Please check your system configuration.${plain}"
    fi
}

install_acme() {
    local tmp_script
    tmp_script="$(mktemp)"
    LOGI "Installing acme.sh..."
    if ! download_file "https://get.acme.sh" "$tmp_script" || [[ ! -s "$tmp_script" ]]; then
        rm -f "$tmp_script"
        LOGE "Failed to download acme.sh installer"
        return 1
    fi
    local rc=0
    (cd ~ && sh "$tmp_script") || rc=$?
    rm -f "$tmp_script"
    if [[ $rc -ne 0 ]]; then
        LOGE "install acme failed"
        return 1
    fi
    LOGI "install acme succeed"
    return 0
}

ssl_cert_issue_main() {
    echo -e "${green}\t1.${plain} Get SSL"
    echo -e "${green}\t2.${plain} Revoke"
    echo -e "${green}\t3.${plain} Force Renew"
    echo -e "${green}\t4.${plain} Self-signed Certificate"
    read -r -p "Choose an option: " choice
    case "$choice" in
        1) ssl_cert_issue ;;
        2)
            local domain=""
            read -r -p "Please enter your domain name to revoke the certificate: " domain
            if ! valid_domain "$domain"; then
                LOGE "Invalid domain name."
                before_show_menu
                return 1
            fi
            ~/.acme.sh/acme.sh --revoke -d "${domain}"
            LOGI "Certificate revoked"
            before_show_menu
            ;;
        3)
            local domain=""
            read -r -p "Please enter your domain name to forcefully renew an SSL certificate: " domain
            if ! valid_domain "$domain"; then
                LOGE "Invalid domain name."
                before_show_menu
                return 1
            fi
            ~/.acme.sh/acme.sh --renew -d "${domain}" --force
            before_show_menu
            ;;
        4)
            generate_self_signed_cert
            ;;
        *)
            echo "Invalid choice"
            before_show_menu
            ;;
    esac
}

ssl_cert_issue() {
    if [[ ! -x "$HOME/.acme.sh/acme.sh" ]]; then
        echo "acme.sh could not be found. Installing it..."
        if ! install_acme; then
            LOGE "install acme failed, please check logs"
            before_show_menu
            return 1
        fi
    fi
    case "${release}" in
    ubuntu | debian | armbian)
        apt-get update && apt-get install -y socat
        ;;
    centos | almalinux | rocky | oracle)
        yum -y update && yum -y install socat
        ;;
    fedora | rhel)
        dnf -y update && dnf -y install socat
        ;;
    arch | manjaro | parch)
        pacman -Sy --noconfirm socat
        ;;
    *)
        echo -e "${red}Unsupported operating system. Please check the script and install the necessary packages manually.${plain}\n"
        before_show_menu
        return 1
        ;;
    esac
    if [[ $? -ne 0 ]]; then
        LOGE "install socat failed, please check logs"
        before_show_menu
        return 1
    else
        LOGI "install socat succeed..."
    fi

    local domain=""
    read -r -p "Please enter your domain name: " domain
    if ! valid_domain "$domain"; then
        LOGE "Invalid or empty domain name."
        before_show_menu
        return 1
    fi
    LOGD "Your domain is: ${domain}, checking..."

    if ~/.acme.sh/acme.sh --list | awk -v d="$domain" 'NR>1 && $1 == d { found=1 } END { exit !found }'; then
        local certInfo
        certInfo=$(~/.acme.sh/acme.sh --list)
        LOGE "System already has a certificate for ${domain}, cannot issue again. Current certs:"
        LOGI "$certInfo"
        before_show_menu
        return 1
    else
        LOGI "Your domain is ready for issuing cert now..."
    fi

    local certPath="/root/cert/${domain}"
    rm -rf "$certPath"
    mkdir -p "$certPath"
    chmod 700 "$certPath"

    local WebPort=""
    read -r -p "Please choose which port to use (default 80): " WebPort
    WebPort="${WebPort:-80}"
    if [[ ! "${WebPort}" =~ ^[0-9]+$ || "${WebPort}" -gt 65535 || "${WebPort}" -lt 1 ]]; then
        LOGE "Your input '${WebPort}' is invalid, using default port 80"
        WebPort=80
    fi
    LOGI "Will use port ${WebPort} to issue certs; please make sure this port is open..."
    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt
    if ! ~/.acme.sh/acme.sh --issue -d "${domain}" --standalone --httpport "${WebPort}"; then
        LOGE "Issue certs failed, please check logs"
        rm -rf "$HOME/.acme.sh/${domain}" "$HOME/.acme.sh/${domain}_ecc"
        before_show_menu
        return 1
    else
        LOGI "Issue certs succeeded, installing certs..."
    fi
    if ! ~/.acme.sh/acme.sh --installcert -d "${domain}" \
        --key-file "${certPath}/privkey.pem" \
        --fullchain-file "${certPath}/fullchain.pem"; then
        LOGE "Install certs failed"
        rm -rf "$HOME/.acme.sh/${domain}" "$HOME/.acme.sh/${domain}_ecc"
        before_show_menu
        return 1
    else
        LOGI "Install certs succeeded, enabling auto renew..."
    fi

    chmod 700 "$certPath"
    chmod 644 "${certPath}/fullchain.pem"
    chmod 600 "${certPath}/privkey.pem"

    if ! ~/.acme.sh/acme.sh --upgrade --auto-upgrade; then
        LOGE "Auto renew setup failed, certs details:"
        ls -lah "$certPath/"
        before_show_menu
        return 1
    else
        LOGI "Auto renew succeeded, certs details:"
        ls -lah "$certPath/"
    fi
    before_show_menu
}

ssl_cert_issue_CF() {
    echo -E ""
    LOGD "******Instructions for use******"
    echo "1) New certificate from Cloudflare"
    echo "2) Force renew existing Certificates"
    echo "3) Back to Menu"
    read -r -p "Enter your choice [1-3]: " choice

    local certBase="/root/cert-CF"

    case "$choice" in
        1|2)
            local force_flag=()
            if [[ "$choice" -eq 2 ]]; then
                force_flag=(--force)
                echo "Forcing SSL certificate reissuance..."
            else
                echo "Starting SSL certificate issuance..."
            fi

            LOGD "******Instructions for use******"
            LOGI "This Acme script requires the following data:"
            LOGI "1. Cloudflare Registered e-mail"
            LOGI "2. Cloudflare Global API Key"
            LOGI "3. The domain name whose DNS is managed by Cloudflare"
            LOGI "4. Certificates will be installed under ${certBase}/<domain>"
            if confirm "Confirmed?[y/n]" "y"; then
                if [[ ! -x "$HOME/.acme.sh/acme.sh" ]]; then
                    echo "acme.sh could not be found. Installing..."
                    if ! install_acme; then
                        LOGE "Install acme failed, please check logs"
                        before_show_menu
                        return 1
                    fi
                fi

                local CF_Domain=""
                LOGD "Please set a domain name:"
                read -r -p "Input your domain here: " CF_Domain
                if ! valid_domain "$CF_Domain"; then
                    LOGE "Invalid or empty domain name."
                    before_show_menu
                    return 1
                fi
                LOGD "Your domain name is set to: ${CF_Domain}"

                local CF_GlobalKey=""
                local CF_AccountEmail=""
                LOGD "Please set the API key:"
                read -rs -p "Input your key here: " CF_GlobalKey
                echo ""
                if [[ -z "${CF_GlobalKey}" ]]; then
                    LOGE "API key cannot be empty."
                    before_show_menu
                    return 1
                fi

                LOGD "Please set up registered email:"
                read -r -p "Input your email here: " CF_AccountEmail
                if [[ -z "${CF_AccountEmail}" ]]; then
                    LOGE "Email cannot be empty."
                    before_show_menu
                    return 1
                fi
                LOGD "Your registered email address is: ${CF_AccountEmail}"

                if ! ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt; then
                    LOGE "Default CA Let's Encrypt failed"
                    before_show_menu
                    return 1
                fi

                local domainDir="${certBase}/${CF_Domain}"
                rm -rf "${domainDir}"
                mkdir -p "${domainDir}"
                chmod 700 "${domainDir}"

                if ! CF_Key="${CF_GlobalKey}" CF_Email="${CF_AccountEmail}" \
                    ~/.acme.sh/acme.sh --issue --dns dns_cf -d "${CF_Domain}" -d "*.${CF_Domain}" "${force_flag[@]}" --log; then
                    LOGE "Certificate issuance failed"
                    before_show_menu
                    return 1
                else
                    LOGI "Certificate issued successfully, installing..."
                fi

                if ! ~/.acme.sh/acme.sh --installcert -d "${CF_Domain}" -d "*.${CF_Domain}" \
                    --fullchain-file "${domainDir}/fullchain.pem" \
                    --key-file "${domainDir}/privkey.pem"; then
                    LOGE "Certificate installation failed"
                    before_show_menu
                    return 1
                else
                    LOGI "Certificate installed successfully, turning on automatic updates..."
                fi

                chmod 700 "${domainDir}"
                chmod 644 "${domainDir}/fullchain.pem"
                chmod 600 "${domainDir}/privkey.pem"

                if ! ~/.acme.sh/acme.sh --upgrade --auto-upgrade; then
                    LOGE "Auto update setup failed"
                    before_show_menu
                    return 1
                else
                    LOGI "The certificate is installed and auto-renewal is turned on."
                    ls -lah "${domainDir}"
                fi
            fi
            show_menu
            ;;
        3)
            echo "Exiting..."
            show_menu
            ;;
        *)
            echo "Invalid choice, please select again."
            show_menu
            ;;
    esac
}

generate_self_signed_cert() {
    local cert_dir="/etc/sing-box"
    mkdir -p "$cert_dir"
    LOGI "Choose certificate type:"
    echo -e "${green}\t1.${plain} Ed25519 (*recommended*)"
    echo -e "${green}\t2.${plain} RSA 2048"
    echo -e "${green}\t3.${plain} RSA 4096"
    echo -e "${green}\t4.${plain} ECDSA prime256v1"
    echo -e "${green}\t5.${plain} ECDSA secp384r1"
    read -r -p "Enter your choice [1-5, default 1]: " cert_type
    cert_type="${cert_type:-1}"

    local algo
    local key_opts=()
    case "$cert_type" in
        1)
            algo="ed25519"
            key_opts=(-newkey ed25519)
            ;;
        2)
            algo="rsa"
            key_opts=(-newkey rsa:2048)
            ;;
        3)
            algo="rsa"
            key_opts=(-newkey rsa:4096)
            ;;
        4)
            algo="ecdsa"
            key_opts=(-newkey ec -pkeyopt ec_paramgen_curve:prime256v1)
            ;;
        5)
            algo="ecdsa"
            key_opts=(-newkey ec -pkeyopt ec_paramgen_curve:secp384r1)
            ;;
        *)
            algo="ed25519"
            key_opts=(-newkey ed25519)
            ;;
    esac

    LOGI "Generating self-signed certificate ($algo)..."
    if openssl req -x509 -nodes -days 3650 "${key_opts[@]}" \
        -keyout "${cert_dir}/self.key" \
        -out "${cert_dir}/self.crt" \
        -subj "/CN=myserver"; then
        chmod 600 "${cert_dir}/self.key"
        chmod 644 "${cert_dir}/self.crt"
        LOGI "Self-signed certificate generated successfully!"
        LOGI "Certificate path: ${cert_dir}/self.crt"
        LOGI "Key path: ${cert_dir}/self.key"
    else
        LOGE "Failed to generate self-signed certificate."
    fi
    before_show_menu
}

show_usage() {
    echo -e "S-UI Next Control Menu Usage"
    echo -e "------------------------------------------"
    echo -e "SUBCOMMANDS:"
    echo -e "s-ui-next              - Admin Management Script"
    echo -e "s-ui-next start        - Start s-ui-next"
    echo -e "s-ui-next stop         - Stop s-ui-next"
    echo -e "s-ui-next restart      - Restart s-ui-next"
    echo -e "s-ui-next status       - Current Status of s-ui-next"
    echo -e "s-ui-next enable       - Enable Autostart on OS Startup"
    echo -e "s-ui-next disable      - Disable Autostart on OS Startup"
    echo -e "s-ui-next log          - Check s-ui-next Logs"
    echo -e "s-ui-next update       - Update"
    echo -e "s-ui-next install      - Install"
    echo -e "s-ui-next uninstall    - Uninstall"
    echo -e "s-ui-next help         - Control Menu Usage"
    echo -e "------------------------------------------"
}

show_menu() {
  echo -e "
  ${green}S-UI Next Admin Management Script ${plain}
————————————————————————————————
  ${green}0.${plain} Exit
————————————————————————————————
  ${green}1.${plain} Install
  ${green}2.${plain} Update
  ${green}3.${plain} Custom Version
  ${green}4.${plain} Uninstall
————————————————————————————————
  ${green}5.${plain} Reset admin credentials to default
  ${green}6.${plain} Set admin credentials
  ${green}7.${plain} View admin credentials
————————————————————————————————
  ${green}8.${plain} Reset Panel Settings
  ${green}9.${plain} Set Panel settings
  ${green}10.${plain} View Panel Settings
————————————————————————————————
  ${green}11.${plain} S-UI Next Start
  ${green}12.${plain} S-UI Next Stop
  ${green}13.${plain} S-UI Next Restart
  ${green}14.${plain} S-UI Next Check State
  ${green}15.${plain} S-UI Next Check Logs
  ${green}16.${plain} S-UI Next Enable Autostart
  ${green}17.${plain} S-UI Next Disable Autostart
————————————————————————————————
  ${green}18.${plain} Enable or Disable BBR
  ${green}19.${plain} SSL Certificate Management
  ${green}20.${plain} Cloudflare SSL Certificate
————————————————————————————————
 "
    show_status s-ui-next
    echo && read -r -p "Please enter your selection [0-20]: " num

    case "${num}" in
    0)
        exit 0
        ;;
    1)
        check_uninstall && install
        ;;
    2)
        check_install && update
        ;;
    3)
        check_install && custom_version
        ;;
    4)
        check_install && uninstall
        ;;
    5)
        check_install && reset_admin
        ;;
    6)
        check_install && set_admin
        ;;
    7)
        check_install && view_admin
        ;;
    8)
        check_install && reset_setting
        ;;
    9)
        check_install && set_setting
        ;;
    10)
        check_install && view_setting
        ;;
    11)
        check_install && start s-ui-next
        ;;
    12)
        check_install && stop s-ui-next
        ;;
    13)
        check_install && restart s-ui-next
        ;;
    14)
        check_install && status s-ui-next
        ;;
    15)
        check_install && show_log s-ui-next
        ;;
    16)
        check_install && enable s-ui-next
        ;;
    17)
        check_install && disable s-ui-next
        ;;
    18)
        bbr_menu
        ;;
    19)
        ssl_cert_issue_main
        ;;
    20)
        ssl_cert_issue_CF
        ;;
    *)
        LOGE "Please enter the correct number [0-20]"
        before_show_menu
        ;;
    esac
}

if [[ $# -gt 0 ]]; then
    case "$1" in
    "start")
        check_install 0 && start s-ui-next 0
        ;;
    "stop")
        check_install 0 && stop s-ui-next 0
        ;;
    "restart")
        check_install 0 && restart s-ui-next 0
        ;;
    "status")
        check_install 0 && status s-ui-next 0
        ;;
    "enable")
        check_install 0 && enable s-ui-next 0
        ;;
    "disable")
        check_install 0 && disable s-ui-next 0
        ;;
    "log")
        check_install 0 && show_log s-ui-next 0
        ;;
    "update")
        check_install 0 && update 0
        ;;
    "install")
        check_uninstall 0 && install 0
        ;;
    "uninstall")
        check_install 0 && uninstall 0
        ;;
    *) show_usage ;;
    esac
else
    show_menu
fi
