// 仅重绘图标时需要本地 sharp。校验使用 Go 标准库。
const fs = require('node:fs');
const path = require('node:path');
const sharp = require('sharp');

const web = path.resolve(__dirname, '../../web');
const mark = fs.readFileSync(path.join(web, 'mark.svg'), 'utf8');
const signal = mark.match(/<g id="signal"[\s\S]*?<\/g>/)?.[0];
if (!signal) throw new Error('无法读取标志图形');
const icons = path.join(web, 'icons');

async function render(name, size, scale = .97) {
  // The wide navigation sprite in mark.svg is not part of the app icon.
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${size * 4}" height="${size * 4}" viewBox="0 0 80 80">
    <rect width="80" height="80" fill="#007aff"/>
    <g transform="translate(40,40) scale(${scale}) translate(-40,-40)">${signal}</g></svg>`;
  await sharp(Buffer.from(svg)).resize(size, size).png({ compressionLevel: 9 }).toFile(path.join(icons, name));
}

async function generate() {
  fs.mkdirSync(icons, { recursive: true });
  await render('icon-192.png', 192);
  await render('icon-512.png', 512);
  // 图形收进直径 80% 的安全圆。
  await render('icon-maskable-512.png', 512, .85);
  await render('apple-touch-icon.png', 180);
}

generate().catch(error => {
  console.error(error.message);
  process.exitCode = 1;
});
