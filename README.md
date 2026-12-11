# Pavé tactile

Transforme votre téléphone en pavé tactile pour ce PC. Rien à installer sur le téléphone.

## Télécharger
Prenez `TouchPad.exe` dans la [dernière release](https://github.com/IceRayZer/app_icepad/releases/latest). C'est un seul fichier, sans installation ni Go. Testé sur Windows 11 ; non testé sur Windows 10.

Pour le compiler vous-même (Go requis) :
```
go build -trimpath -ldflags "-s -w -H=windowsgui" -o TouchPad.exe .
```

## Démarrer
1. Double-cliquez sur `TouchPad.exe`. Aucune fenêtre noire : le programme tourne en arrière-plan et ouvre dans votre navigateur une page avec le QR code.
2. Scannez le QR code avec l'appareil photo du téléphone, connecté au **même Wi-Fi** que le PC.
3. C'est prêt. Pour ne plus scanner : dans le navigateur du téléphone, « Ajouter à l'écran d'accueil ».

Double-cliquer de nouveau sur `TouchPad.exe` rouvre cette page. Elle contient aussi la case « Démarrer avec Windows » (lancement automatique et silencieux à l'ouverture de session) et le bouton « Quitter ». Sans la page, le programme se ferme aussi depuis le Gestionnaire des tâches (`TouchPad.exe`).

### Premier lancement
- **SmartScreen** (« Windows a protégé votre ordinateur ») : l'exe n'est pas signé. Cliquez sur « Informations complémentaires », puis « Exécuter quand même ». Un antivirus peut aussi le signaler à tort, car il simule la souris et le clavier. Le code est ici en entier, et l'empreinte SHA-256 de chaque release est indiquée dans ses notes.
- **Le téléphone affiche « adresse inaccessible » (`ERR_ADDRESS_UNREACHABLE`)** : le téléphone n'atteint pas le PC par l'adresse du QR code. La page du QR code liste toutes les adresses du PC (Wi-Fi, câble, VPN) : touchez un autre réseau et scannez de nouveau. Vérifiez aussi que le téléphone est sur le même Wi-Fi que le PC, sans VPN ni données mobiles. Les Wi-Fi d'école, d'entreprise ou d'invité isolent souvent les appareils : utilisez alors le partage de connexion du téléphone (le PC s'y connecte) ou le « Point d'accès sans fil mobile » de Windows (le téléphone s'y connecte), puis rechargez la page du QR code.
- **Où le placer** : dans un dossier où vous pouvez écrire (Téléchargements, Documents, Bureau), pas dans `Program Files` : il y crée `touchpad.json` (vos réglages et votre jeton de connexion personnel). Ne partagez jamais ce fichier.
- **Pare-feu** : cochez « Réseaux privés », puis Autoriser. Si le téléphone ne se connecte pas, vérifiez que le Wi-Fi est réglé en **réseau privé** dans Windows (Paramètres > Réseau et Internet > Wi-Fi > votre réseau).

## Gestes
| Doigts | Geste | Action |
|---|---|---|
| 1 | glisser | déplacer le pointeur |
| 1 | toucher | clic gauche (deux fois = double-clic) |
| 1 | toucher puis glisser | glisser-déposer |
| 2 | glisser | défiler |
| 2 | toucher | clic droit |
| 2 | pincer / écarter | zoom |
| 3 | gauche / droite | changer de fenêtre (lever les doigts pour valider) |
| 3 | haut / bas | vue des tâches / afficher le bureau |
| 3 | toucher | clic milieu |
| 4 | gauche / droite | bureau virtuel précédent / suivant (continuez pour en passer plusieurs) |
| 5 | poser | ouvrir le panneau d'actions et réglages |

L'écran entier est le pavé. Au premier toucher, la page passe en plein écran : la barre d'adresse et les barres d'Android disparaissent.

Chaque geste a aussi un bouton dans le panneau (5 doigts), dont les clics gauche et droit, qui restent enfoncés tant que le doigt est posé.

Le défilement à deux doigts continue sur sa lancée après un geste rapide (inertie) ; reposer un doigt l'arrête. Le sélecteur de fenêtres s'arrête aux bords au lieu de boucler.

## Réglages
- Sur le téléphone, panneau (5 doigts) : vitesse et accélération du pointeur (0 = vitesse constante), vitesse du défilement, pavé en paysage, bande de défilement optionnelle, vibrations (Android).
- L'accélération Windows (« Améliorer la précision du pointeur ») ne s'applique pas au pavé : seule celle du téléphone compte. Votre souris garde son réglage.
- Sur le PC, `touchpad.json` à côté de l'exe (créé au premier lancement) : accélération, vitesse de défilement, sens naturel, seuils du toucher, et l'action de chaque geste (ex. `"4up": "Win+Tab"`, `"switcher"`, ou `""` pour rien). Relancez l'exe après modification. Pour révoquer les téléphones déjà associés, videz `"Token"`.

## Limites connues
- Les fenêtres lancées **en administrateur** ignorent le pavé. Lancez `TouchPad.exe` en administrateur si besoin.
- L'écran du téléphone peut se mettre en veille (le navigateur ne permet de l'en empêcher qu'en HTTPS). La reconnexion est automatique au réveil ; allongez la mise en veille du téléphone si ça gêne.
- Si « Améliorer la précision du pointeur » est activé dans Windows, il s'ajoute à l'accélération du pavé : baissez `Accel` dans `touchpad.json` si le pointeur s'emballe.
- Un seul appareil à la fois : le dernier connecté prend la main, l'autre affiche « Touchez pour reprendre ».
- Latence : préférez le Wi-Fi 5 GHz. L'aller-retour en ms s'affiche en haut de l'écran.
