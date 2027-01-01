import { createHash } from 'node:crypto';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { it, expect } from 'vitest';
import { checkClipBudget, checkVariants } from '../../../scripts/check-variants.mjs';

it('独立分档与基线预算、摘要、实际尺寸、文件缺失', () => {
  expect(checkClipBudget(2048,5<<20)).toBe(true);
  expect(() => checkClipBudget(2048,(6<<20)+1)).toThrow();
  expect(() => checkClipBudget(960,2<<20)).toThrow();
  const dir = mkdtempSync('.variant-');
  try {
    const f = path.join(dir,'variants.v1.json');
    expect(checkVariants(f)).toBe(0);
    const body = readFileSync('public/sprites/gaze/left.webp');
    const hash = (v:Buffer|string) => createHash('sha256').update(v).digest('hex');
    const meta = {width:960,height:960,bytes:body.length,sha256:hash(body)};
    function write() {
      const m = JSON.stringify({version:3,packWidth:960,canvas:{width:1024,height:1024},
        backgrounds:{desk:{noon:'a.webp'}},files:{'a.webp':meta}});
      writeFileSync(path.join(dir,'a.json'),m);
      writeFileSync(f,JSON.stringify({version:1,logicalWidth:1024,tiers:[{skin:'default',group:'background',
        manifest:'a.json',packWidth:960,bytes:body.length,source:'restored',assetRevision:'r1',sha256:hash(m)}]}));
    }
    write();
    expect(()=>checkVariants(f)).toThrow();
    writeFileSync(path.join(dir,'a.webp'),body);
    expect(checkVariants(f)).toBe(1);
    meta.height=2048;
    write();
    expect(()=>checkVariants(f)).toThrow(/尺寸/);
    meta.sha256='0'.repeat(64);
    write();
    expect(()=>checkVariants(f)).toThrow(/摘要/);
  } finally { rmSync(dir,{recursive:true,force:true}); }
});

it('内置 512/2048 高清档索引通过离线核验（基包 960 之外）', () => {
  const builtin = fileURLToPath(new URL('../../../public/sprites-hd/variants.v1.json', import.meta.url));
  expect(checkVariants(builtin)).toBe(6);
});

const delivery = process.env.AMADEUS_ART_DELIVERY;
it.skipIf(!delivery || !existsSync(delivery))('外部静态九组与隔离试片三档通过离线核验', () => {
  expect(checkVariants(path.join(delivery!,'static/variants.v1.json'))).toBe(9);
  expect(checkVariants(path.join(delivery!,'test-only/variants.v1.json'))).toBe(3);
  const release = path.join(delivery!, 'release/variants.v1.json');
  if (existsSync(release)) expect(checkVariants(release)).toBe(9);
});
