# 録画: neoskkd を学習の記録が空の --state と --take-user-dict goda=<main.go の UserDictionary> で起動し、
# init.lua で Neovim を開いて (g:goda_skk#config_dir に main.go のモジュール)、vhs demo.tape。パスは録画した環境のもの。
# neoskkd のデモ: goda-skk.vim だけを入れた Neovim で、同音異義語を文脈で変換する
Output demo.gif
Set FontFamily "Noto Sans Mono CJK JP"
Set FontSize 40
Set Width 1560
Set Height 380
Set Padding 30
Set TypingSpeed 110ms
Set Shell bash
Set Theme "Builtin Dark"

Hide
Type "clear; XDG_CONFIG_HOME=/nonexistent /tmp/nvim-linux-x86_64/bin/nvim -u /home/user/demo/nvim/init.lua -i NONE" Enter
Sleep 2s
Type "i"
Ctrl+J
Type "a"
Sleep 3s
Backspace
Sleep 1s
Show

Sleep 800ms
Type "Kinjo " Sleep 500ms Type "noKouen " Sleep 1s
Type "deAsoBu." Sleep 400ms
Type "Kyouju " Sleep 500ms Type "noKouen " Sleep 1s
Type "woKiKu" Sleep 600ms Type "." Sleep 400ms
Type "Gekidan " Sleep 500ms Type "noKouen " Sleep 1s
Type "woMiRu." Sleep 400ms
Enter
Type "matatonaiKikai " Sleep 1s Type "da." Sleep 400ms
Type "FuruI" Sleep 400ms Type "Kikai " Sleep 1s
Type "gaUgoKanai." Sleep 400ms
Enter
Type "Ki " Sleep 500ms Type "gaKiKu" Sleep 1s Type "." Sleep 400ms
Type "Kusuri " Sleep 500ms Type "gaKiKu" Sleep 1s Type "." Sleep 400ms
Type "Ongaku " Sleep 500ms Type "woKiKu" Sleep 1s Type "."
Sleep 3s
Sleep 500ms
