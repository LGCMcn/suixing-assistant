// 仅重绘图标时需要本地 sharp。校验使用 Go 标准库。
const fs = require('node:fs');
const path = require('node:path');
const sharp = require('sharp');

const web = path.resolve(__dirname, '../../web');
const mark = fs.readFileSync(path.join(web, 'mark.svg'));
const icons = path.join(web, 'icons');
const background = '#0b685a';

async function render(name, size, inset = 0) {
  const side = size - 2 * inset;
  // 40 单位的原图先按至少四倍尺寸栅格化。用标志底色填满圆角，轮廓交给系统裁切。
  const icon = sharp(mark, { density: 72 * Math.ceil(4 * side / 40) })
    .resize(side, side)
    .flatten({ background });
  if (inset) {
    icon.extend({ top: inset, right: inset, bottom: inset, left: inset, background });
  }
  await icon.png({ compressionLevel: 9 }).toFile(path.join(icons, name));
}

async function generate() {
  fs.mkdirSync(icons, { recursive: true });
  await render('icon-192.png', 192);
  await render('icon-512.png', 512);
  // 收进 32px，确保两侧小圆和描边也在直径 80% 的安全圆内。
  await render('icon-maskable-512.png', 512, 32);
  await render('apple-touch-icon.png', 180);
}

generate().catch(error => {
  console.error(error.message);
  process.exitCode = 1;
});
