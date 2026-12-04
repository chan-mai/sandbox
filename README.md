# sandbox-image

![NixOS](https://img.shields.io/badge/NixOS-5277C3?style=flat-square&logo=nixos&logoColor=white)
![Firecracker](https://img.shields.io/badge/Firecracker-FF9900?style=flat-square)
![Xfce](https://img.shields.io/badge/Xfce-2284F2?style=flat-square&logo=xfce&logoColor=white)
![Selkies](https://img.shields.io/badge/Selkies-555555?style=flat-square)

[microvm.nix](https://github.com/microvm-nix/microvm.nix)で構築した、Firecracker上で動作するNixOSのサンドボックス用VMイメージです。
XfceのデスクトップとChromiumを含み, デスクトップの画面を[Selkies](https://github.com/selkies-project/selkies)でWebブラウザへ配信します。

## 開発環境の構築

macOS上のLima VMで, nested virtualizationを利用してLima VM内でFirecrackerを起動します。

macOSでLima VMを作成し, Lima VMのシェルに入ります。

```sh
nix develop
./dev/lima/up.sh
limactl shell sandbox-host
```

Lima VM内のリポジトリのディレクトリでゲストをビルドして起動します。

```sh
runner=$(nix build --no-link --print-out-paths "path:.#runner")
sudo ./dev/fc/net-up.sh
sudo ./dev/fc/run.sh "$runner"
```

Lima VMの別のシェルでvsockをTCPへ中継します。

```sh
sudo python3 ./dev/fc/vsock-proxy.py --vsock-port 8080 --listen-port 18080 &
sudo python3 ./dev/fc/vsock-proxy.py --vsock-port 9222 --listen-port 19222 &
```

macOSのWebブラウザで<http://127.0.0.1:18080/>を開くとデスクトップが表示され, CDPには<http://127.0.0.1:19222>で接続できます。
