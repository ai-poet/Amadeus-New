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


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def check_image(target, width):
    with Image.open(target) as image:
        assert image.format == 'WEBP' and image.mode == 'RGBA'
        assert image.size == (width, width)
        alpha = image.getchannel('A')
        low, high = alpha.getextrema()
        assert low == 0 and high > 0
        return alpha


def verify_legacy(root):
    count = 0
    for group in ('static', 'test-only'):
        directory = root / group
        if not (directory / 'variants.v1.json').exists():
            continue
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
                        assert sha256(data) == frame['sha256']
                # Cross-clip common neutral and identical endpoints are checked by check-variants.
                for frame in [clip, *clip['frames']]:
                    left, top, right, bottom = frame['alphaBBox']
                    assert 0 < left < right < width and 0 < top < bottom <= width
                    xywh = (left, top, right - left, bottom - top)
                    for key, px in zip(('x', 'y', 'width', 'height'), xywh):
                        assert abs(frame['content'][key] * width - px) < .001
            for file in files:
                target = local(directory, file['path'])
                alpha = check_image(target, width)
                if 'alphaBBox' in file:
                    assert alpha.getextrema()[1] == 255 and tuple(file['alphaBBox']) == alpha.getbbox()
                count += 1
    print(f'已解码并核验旧交付 {count} 张 WebP 的尺寸、透明度及动作边界')
    return count


def verify_release(root):
    """核验 alpha6 release 双入口目录：默认相对组清单目录，圣诞相对皮肤子索引目录。"""
    release = root / 'release'
    index_path = release / 'variants.v1.json'
    if not index_path.exists():
        return 0
    root_index = json.loads(local(release, 'variants.v1.json').read_bytes())
    assert root_index['kind'] == 'independent-skin-indexes'
    assert root_index['version'] == 1 and root_index['logicalWidth'] == 1024
    assert root_index['source'] == 'restored'
    total_tiers = 0
    total_webp = 0
    total_bytes = 0
    for entry in root_index['entries']:
        assert entry['skin'] in ('default', 'christmas')
        sub_path = local(release, entry['path'])
        sub_bytes = sub_path.read_bytes()
        assert len(sub_bytes) == entry['bytes'] and sha256(sub_bytes) == entry['sha256']
        sub = json.loads(sub_bytes)
        assert sub['version'] == 1 and sub['logicalWidth'] == 1024
        skin_dir = sub_path.parent
        # 两份总清单不包含自身；这里逐项核对交付根目录记录的大小和摘要。
        skin_manifest = json.loads(local(skin_dir, 'manifest.json').read_bytes())
        recorded = skin_manifest.get('files', [])
        if 'fileCount' in skin_manifest:
            assert len(recorded) == skin_manifest['fileCount']
        for item in recorded:
            target = local(skin_dir, item['path'])
            data = target.read_bytes()
            assert len(data) == item['bytes'] and sha256(data) == item['sha256'], item['path']
        for tier in sub['tiers']:
            assert tier['source'] == 'restored' and tier['skin'] == entry['skin']
            manifest_path = local(skin_dir, tier['manifest'])
            manifest_bytes = manifest_path.read_bytes()
            assert sha256(manifest_bytes) == tier['sha256'], tier['manifest']
            if 'manifestBytes' in tier:
                assert len(manifest_bytes) == tier['manifestBytes'], tier['manifest']
            manifest = json.loads(manifest_bytes)
            raw_files = manifest['files']
            assert isinstance(raw_files, list) and len(raw_files) == manifest['fileCount']
            width = tier['packWidth']
            first = raw_files[0]['path']
            if first.startswith(f'{width}/'):
                # 圣诞子索引：文件相对 christmas/ 皮肤根，路径自带档位前缀。
                media_root = skin_dir
                rels = [f['path'] for f in raw_files]
                assert all(rel.startswith(f'{width}/sprites/') for rel in rels)
            else:
                # 默认子索引：文件相对 960/512/2048 组清单所在目录。
                media_root = manifest_path.parent
                rels = [f['path'] for f in raw_files]
                assert all(rel.startswith(('sprites/', 'gaze/')) for rel in rels)
            tier_bytes = 0
            for f, rel in zip(raw_files, rels):
                assert f['path'] == rel and f['bytes'] > 0 and len(f['sha256']) == 64
                target = local(media_root, rel)
                data = target.read_bytes()
                assert len(data) == f['bytes'] and sha256(data) == f['sha256'], rel
                tier_bytes += len(data)
                check_image(target, width)
                total_webp += 1
            assert tier_bytes == tier['bytes'], tier['manifest']
            total_tiers += 1
            total_bytes += tier_bytes
        # 皮肤根总清单里的 9 组清单也应与子索引摘要一致（记录为证据，不重复解码）。
    assert total_tiers == 9 and total_webp == 1824, (total_tiers, total_webp)
    print(f'已核验 release 双入口 {total_tiers} 组、{total_webp} 张 WebP，共 {total_bytes} 字节')
    return total_webp


if __name__ == '__main__':
    if not __debug__:
        raise RuntimeError('需要启用断言')
    base = Path(sys.argv[1])
    verify_legacy(base)
    verify_release(base)
