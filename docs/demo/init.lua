-- neoskkd のデモ用の最小の設定: goda.vim と goda-skk.vim だけ
local demo = '/home/user/demo'
vim.opt.runtimepath:prepend(demo .. '/goda.vim')
vim.opt.runtimepath:prepend(demo .. '/goda-skk.vim')
vim.g['goda_skk#config_dir'] = demo .. '/nvim/goda-skk'
vim.opt.shadafile = 'NONE'
vim.opt.swapfile = false
vim.opt.laststatus = 0
vim.opt.ruler = false
vim.opt.showmode = false
vim.opt.shortmess:append('I')
vim.opt.wrap = true
vim.keymap.set({'i', 'c'}, '<C-j>', '<Plug>(goda-skk-enable)')
