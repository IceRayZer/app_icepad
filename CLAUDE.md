# Pavé tactile (téléphone → Windows)

Plan de référence : `plan.md` (non publié).

## Fichiers
- `main.go` : serveur HTTP/WebSocket, QR code, injection `SendInput`, config `touchpad.json`.
- `gestures.go` : moteur de gestes (pur, sans Windows). `gestures_test.go` : tests en tables par rejeu.
- `index.html` : page du téléphone, intégrée à l'exe via `go:embed`.

## Commandes (Go dans `C:\Program Files\Go\bin`)
- Tests : `go test ./...`
- Build : `go build -trimpath -ldflags "-s -w -H=windowsgui" -o TouchPad.exe .` (`-H=windowsgui` : pas de fenêtre console)
- Release : compiler depuis un arbre propre, puis `gh release create vX.Y.Z TouchPad.exe` avec l'empreinte SHA-256 dans les notes.

## Protocole (little-endian, unités de 1/8 px CSS)
- `0 n t:u32 dx:i16 dy:i16 dpinch:i16` : frame (n doigts, t horloge téléphone en ms)
- `1 bouton etat` : bouton à l'écran (0 gauche, 1 droit, 2 milieu)
- `3 dy:i16` : bande de défilement
- `9 t:u32` : sonde de latence, renvoyée telle quelle (sert aussi de battement de cœur, 1/s)
- texte : `sens <x>`, `scroll <x>` ou nom d'action (`taskview`, `desktop`, `windows`, `vdleft`, `vdright`, `zoomin`, `zoomout`, `esc`, `enter`)
- PC → téléphone : `1` = vibration. Fermeture 4000 = remplacé par un autre appareil.

## Règles
- Toute touche/bouton maintenu passe par `Engine.key/btn` pour que `Reset()` le relâche.
- Un nouveau geste = une ligne dans `TestGestures` d'abord.
- Pas de nouvelle dépendance (stdlib + gorilla/websocket + go-qrcode).
