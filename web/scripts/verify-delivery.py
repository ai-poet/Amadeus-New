"""对离线交付做像素复核。只读取指定目录，不解包执行源文件。"""
import hashlib
import json
import sys
import zipfile
from pathlib import Path

from PIL import Image


def local(root, rel):
    target = (root / rel).resolve(strict=True)
    assert target.is_relative_to(root.resolve())
    return target


def verify(root):
    count = 0
    for group in ('static', 'test-only'):
        directory = root / group
        index = json.loads(local(directory, 'variants.v1.json').read_bytes())
        for tier in index['tiers']:
            width = tier['packWidth']
            manifest = json.loads(local(directory, tier['manifest']).read_bytes())
            files = list(manifest.get('files', []))
            for clip in manifest.get('clips', []):
                files.extend(clip['frames'])
                source = json.loads(local(directory, clip['sourceRecord']['path']).read_bytes())
                with zipfile.ZipFile(local(directory, source['archive']['path'])) as archive:
                    assert len(archive.infolist()) == source['frameCount']
                    for frame in source['frames']:
                        data = archive.read(frame['file'])
                        assert hashlib.sha256(data).hexdigest() == frame['sha256']
                # Cross-clip common neutral and identical endpoints are checked by check-variants.
                for frame in [clip, *clip['frames']]:
                    left, top, right, bottom = frame['alphaBBox']
                    assert 0 < left < right < width and 0 < top < bottom <= width
                    xywh = (left, top, right - left, bottom - top)
                    for key, px in zip(('x', 'y', 'width', 'height'), xywh):
                        assert abs(frame['content'][key] * width - px) < .001
            for file in files:
                target = local(directory, file['path'])
                with Image.open(target) as image:
                    assert image.format == 'WEBP' and image.mode == 'RGBA'
                    assert image.size == (width, width)
                    alpha = image.getchannel('A')
                    low, high = alpha.getextrema()
                    assert low == 0 and high > 0
                    if 'alphaBBox' in file:
                        assert high == 255 and tuple(file['alphaBBox']) == alpha.getbbox()
                count += 1
    print(f'已解码并核验 {count} 张 WebP 的尺寸、透明度及动作边界')


if __name__ == '__main__':
    if not __debug__:
        raise RuntimeError('需要启用断言')
    verify(Path(sys.argv[1]))
