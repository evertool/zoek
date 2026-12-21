#!/usr/bin/env python3
"""批量将 redmini/ 下所有 JS 文件中的 wx. API 调用替换为 xhs."""
import os, re, sys

root_dir = sys.argv[1] if len(sys.argv) > 1 else '.'
files = []
for root, dirs, fnames in os.walk(root_dir):
    if 'miniprogram_npm' in root or 'node_modules' in root or 'assets/animations' in root:
        continue
    for f in fnames:
        if f.endswith('.js'):
            files.append(os.path.join(root, f))

files.sort()

for fpath in files:
    with open(fpath, 'r', encoding='utf-8') as f:
        content = f.read()
    original = content
    content = re.sub(r'\bwx\.', 'xhs.', content)
    if content != original:
        with open(fpath, 'w', encoding='utf-8') as f:
            f.write(content)
        replaced = original.count('wx.') - content.count('wx.')
        print(f'{fpath}: {replaced} replacements')
    else:
        print(f'{fpath}: no changes')
