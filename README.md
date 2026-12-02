# Discord Silencer

Lower Discord's volume with one click from the Windows system tray, without muting it.

I made this because I kept trying to watch YouTube videos while people were talking in voice chat, and muting Discord wasn't what I wanted. Now I just click the tray icon to turn Discord down, and click again to turn it back up.

| Normal | Quiet |
|:---:|:---:|
| ![Discord Silencer tray icon on Normal](screenshots/tray-normal.png) | ![Discord Silencer tray icon on Quiet](screenshots/tray-quiet.png) |

![Discord Silencer right-click menu](screenshots/menu.png)

## How it works

- **Left-click** the tray icon to switch between **Normal** and **Quiet**
- **Right-click** to set the volume for each profile (Normal is 100% and Quiet is 30% by default)
- Green icon = Normal, orange icon = Quiet
- Only Discord's volume changes. YouTube, games and everything else stay the same
- Optional "Start with Windows" in the right-click menu

If you want an exact value like 23%, use "Edit settings file" in the menu. You can also change `process` in that file to use it with an app other than Discord.

## Download

Get `DiscordSilencer.exe` from this repo and run it. No install needed.

Windows SmartScreen might warn you the first time because the exe isn't signed. Click "More info" and then "Run anyway".

## Build it yourself

You need [Go](https://go.dev/dl/):

```
go build -ldflags "-H windowsgui -s -w" -o DiscordSilencer.exe
```

Works on Windows 10 and 11.
