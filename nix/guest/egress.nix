{
  config,
  lib,
  pkgs,
  ...
}:
let
  # ルートファイルシステムは非永続, コールドブート後にorchestratorが再導入
  dir = "/run/sandbox-egress";
  bundle = "${dir}/bundle.crt";
  systemBundle = "/etc/ssl/certs/ca-certificates.crt";
  browser = config.users.users.browser;

  updateBundle = pkgs.writeShellApplication {
    name = "sandbox-egress-bundle";
    runtimeInputs = [ pkgs.coreutils ];
    text = ''
      mkdir -p ${dir}
      tmp=$(mktemp ${dir}/bundle.XXXXXX)
      cat ${config.security.pki.caBundle} > "$tmp"
      if [ -s ${dir}/ca.pem ]; then
        printf '\n' >> "$tmp"
        cat ${dir}/ca.pem >> "$tmp"
      fi
      chmod 644 "$tmp"
      mv "$tmp" ${bundle}
    '';
  };

  # 標準入力のPEMを導入, orchestratorから実行
  install = pkgs.writeShellApplication {
    name = "sandbox-egress-ca";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.diffutils
      pkgs.openssl
      pkgs.nssTools
      pkgs.util-linux
      pkgs.systemd
    ];
    text = ''
      new=$(mktemp)
      trap 'rm -f "$new"' EXIT
      cat > "$new"
      openssl x509 -in "$new" -noout
      if [ -f ${dir}/ca.pem ] && cmp -s "$new" ${dir}/ca.pem; then
        exit 0
      fi
      mkdir -p ${dir}
      install -m 644 "$new" ${dir}/ca.pem
      ${lib.getExe updateBundle}

      db=${browser.home}/.pki/nssdb
      as_browser() { runuser -u ${browser.name} -- "$@"; }
      as_browser mkdir -p "$db"
      if [ ! -f "$db/cert9.db" ]; then
        as_browser certutil -d "sql:$db" -N --empty-password
      fi
      as_browser certutil -d "sql:$db" -D -n sandbox-egress 2>/dev/null || true
      as_browser certutil -d "sql:$db" -A -t C,, -n sandbox-egress -i ${dir}/ca.pem

      # Chromium再起動でCAを反映
      if systemctl --user -M ${browser.name}@ is-active --quiet chromium.service; then
        systemctl --user -M ${browser.name}@ restart chromium.service
      fi
    '';
  };
in
{
  environment.systemPackages = [ install ];

  # 起動時生成のバンドルを参照
  environment.etc."ssl/certs/ca-certificates.crt".source = lib.mkForce bundle;
  environment.etc."ssl/certs/ca-bundle.crt".source = lib.mkForce bundle;
  environment.etc."pki/tls/certs/ca-bundle.crt".source = lib.mkForce bundle;

  environment.variables = {
    SSL_CERT_FILE = systemBundle;
    REQUESTS_CA_BUNDLE = systemBundle;
    NODE_EXTRA_CA_CERTS = systemBundle;
  };

  systemd.services.sandbox-egress-bundle = {
    description = "Build the CA bundle including the egress proxy CA";
    wantedBy = [ "sysinit.target" ];
    before = [ "sysinit.target" ];
    after = [ "local-fs.target" ];
    unitConfig.DefaultDependencies = false;
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = lib.getExe updateBundle;
    };
  };
}
