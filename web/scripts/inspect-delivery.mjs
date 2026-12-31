import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import assert from 'node:assert/strict';

// Convert offline artwork inventories into validation inputs only. Nothing here
// is imported by the WebView. Test artwork must never become a skin fallback.
export const identicalEndpoints = Symbol('verified neutral endpoints');
export function inspectDelivery(m, tier, root, resolve) {
  for (const key of ['skin','group','packWidth','assetRevision','source','bytes']) assert.equal(m[key],tier[key]);
  const prefix = tier.skin + '/' + tier.packWidth + '/';
  const files = {};
  const out = { version: 3, canvas: {width:m.logicalWidth, height:m.logicalWidth},
    skin:m.skin, packWidth:m.packWidth, files };
  if (Array.isArray(m.files)) {
    assert.equal(m.fileCount,m.files.length);
    if (m.group === 'gaze') out.gaze = { packWidth:m.packWidth };
    else out.expressions = {};
    for (const f of m.files) {
      assert.equal(f.source,m.source);
      assert.ok(f.path.startsWith(prefix));
      const rel = f.path.slice(prefix.length);
      files[rel] = f;
      if (out.gaze) out.gaze[f.layer] = rel;
      else {
        assert.equal(rel,'sprites/' + f.expression + '/' + f.layer + '.webp');
        const e = out.expressions[f.expression] ??= {rig:{}};
        if (f.layer === 'underlay') e.underlay = path.basename(rel);
        else if (!f.layer.startsWith('pose-')) e.rig[f.layer] = path.basename(rel);
      }
    }
    return out;
  }
  function verified(ref) {
    const data = readFileSync(resolve(root,ref.path));
    assert.equal(data.length,ref.bytes);
    assert.equal(createHash('sha256').update(data).digest('hex'),ref.sha256);
    return data;
  }
  function isolated(entry) {
    assert.equal(entry.skin,'original_test');
    assert.equal(entry.testOnly,true);
    assert.equal(entry.productionReady,false);
    assert.equal(entry.autoLoad,false);
  }
  isolated(tier);
  isolated(m);
  assert.equal(m.colorSpace,'sRGB');
  assert.equal(m.format,'image/webp');
  out.clips = {};
  const neutral = m.clips[0].frames[0].sha256;
  for (const c of m.clips) {
    isolated(c);
    const src = JSON.parse(verified(c.sourceRecord));
    isolated(src);
    assert.equal(src.id,c.id);
    assert.equal(src.width,2048);
    assert.equal(src.height,2048);
    assert.equal(src.fps,24);
    assert.equal(src.audio,false);
    assert.equal(src.frameCount,3*c.frames.length);
    verified(src.archive);
    assert.equal(c.from,c.to);
    assert.equal(c.from,'cenlan_neutral');
    assert.equal(c.frameCount,c.frames.length);
    assert.equal(c.logicalWidth,m.logicalWidth);
    assert.equal(c.width,m.packWidth);
    assert.equal(c.height,m.packWidth);
    assert.equal(c.scale,m.logicalWidth/m.packWidth);
    assert.equal(c.idleRule.weight,c.id === 'idle_window' ? 18 : 15);
    assert.equal(c.idleRule.minIdleMs,90000);
    assert.equal(c.fadeInMs,140);
    assert.equal(c.fadeOutMs,180);
    assert.equal(c.bytes,c.frames.reduce((n,f) => n+f.bytes,0));
    assert.equal(c.frames[0].sha256,neutral);
    assert.equal(c.frames.at(-1).sha256,neutral);
    for (const suffix of ['light','dark']) resolve(root,'qa/'+c.id+'/'+m.packWidth+'-'+suffix+'.jpg');
    resolve(root,'qa/'+c.id+'/review.md');
    out.clips[c.id] = {
      ...c, from:{expression:c.from},to:{expression:c.to},backgrounds:c.applicableBackgrounds,
      suppress:c.suppress.map(s => s === 'breathing' ? 'breath' : s),
      bounds:c.frames.map(f => f.alphaBBox),
      content:{widthRatio:c.content.width,heightRatio:c.content.height},
      frames:c.frames.map((f,i) => {
        assert.equal(f.frameIdx,i);
        assert.equal(f.startMs,i*125);
        assert.equal(f.durationMs,125);
        assert.equal(f.sourceFrame,i*3);
        assert.ok(f.path.startsWith(m.packWidth+'/clips/'+c.id+'/'));
        const rel = f.path.slice(f.path.indexOf('/')+1);
        files[rel] = f;
        return rel;
      }),
      // All four endpoints have identical bytes at this width. Thus the alpha
      // masks and every face crop are identical, with zero anchor displacement.
      [identicalEndpoints]: true,
    };
  }
  assert.deepEqual(Object.keys(out.clips).sort(),['idle_hair','idle_window']);
  return out;
}
