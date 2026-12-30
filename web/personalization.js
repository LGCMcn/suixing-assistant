(() => {
  'use strict';

  const defaultName = '随行助手';
  const side = 192;
  const jpegPrefix = 'data:image/jpeg;base64,';
  const maxEncoded = Math.ceil(20 * 1024 / 3) * 4;
  let active;

  function node(tag, cls, text) {
    const el = document.createElement(tag);
    if (cls) el.className = cls;
    if (text != null) el.textContent = text;
    return el;
  }

  function title(data) {
    return data?.SiteName?.trim() || defaultName;
  }

  function portrait(target, name, src) {
    const initial = [...name][0] || '';
    target.textContent = initial;
    if (!name || typeof src !== 'string' || src.length > jpegPrefix.length + maxEncoded ||
        !/^data:image\/jpeg;base64,[A-Za-z0-9+/]+={0,2}$/.test(src)) return;
    const img = node('img');
    img.alt = '';
    img.onerror = () => { if (img.parentNode === target) target.textContent = initial; };
    img.src = src;
    target.replaceChildren(img);
  }

  function paint(data) {
    const user = data?.User;
    if (active && (active.id !== user?.ID || active.admin !== user?.Admin)) unmount();
    const brands = document.querySelectorAll('[data-site-name]');
    const previous = brands[0]?.textContent || defaultName;
    const site = title(data);
    for (const brand of brands) brand.textContent = site;
    if (site !== previous && document.title.endsWith(' · ' + previous)) {
      document.title = document.title.slice(0, -previous.length) + site;
    }
    const name = user ? data.Nickname || user.Name : '';
    const who = document.getElementById('who');
    const avatar = document.getElementById('avatar');
    if (who) who.textContent = name;
    if (avatar) portrait(avatar, name, user && data.Avatar);
  }

  function field(id, label, value, placeholder, type = 'text') {
    const input = node('input');
    input.id = 'identity-' + id;
    input.type = type;
    input.value = value;
    input.placeholder = placeholder;
    input.autocomplete = type === 'password' ? 'current-password' : 'off';
    input.spellcheck = false;
    input.autocapitalize = 'off';
    const row = node('label', '', label);
    row.append(input);
    return { row, input };
  }

  function button(text, cls = '') {
    const el = node('button', cls, text);
    el.type = 'button';
    return el;
  }

  function editor(view, op, caption, success, collect, saved) {
    const form = node('form', 'card identity-panel');
    form.method = 'post';
    const fields = node('fieldset');
    const error = node('div', 'error');
    error.setAttribute('role', 'alert');
    const save = node('button', 'primary', caption);
    save.type = 'submit';
    fields.append(error, save);
    form.append(fields);
    view.root.append(form);
    form.onsubmit = async event => {
      event.preventDefault();
      if (active !== view) return;
      if (view.saving) {
        error.textContent = '正在保存，请稍后再试。';
        return;
      }
      error.textContent = '';
      view.saving = true;
      fields.disabled = true;
      form.setAttribute('aria-busy', 'true');
      let written = false;
      try {
        const body = { ExpectedUserID: view.id, ...collect() };
        await view.ctx.api('personalization/' + op, body, { signal: view.controller.signal });
        if (active !== view) return;
        written = true;
        const data = await view.ctx.refresh();
        if (active !== view || data?.User?.ID !== view.id) return;
        saved(data);
        view.ctx.notify(success);
      } catch (err) {
        if (active !== view || err.name === 'AbortError') return;
        error.textContent = written ? '已保存，读取新资料失败，请刷新页面。' : err.message || '保存失败，请重试。';
      } finally {
        fields.disabled = false;
        view.saving = false;
        form.removeAttribute('aria-busy');
      }
    };
    return { fields, save, error };
  }

  function labelValue(input) {
    const value = input.value.trim();
    if ([...value].length > 32) throw new Error('昵称最多 32 个字符。');
    return value;
  }

  function siteEditor(view) {
    const site = field('site', '站点昵称', view.ctx.state.SiteName || '', defaultName);
    const panel = editor(view, 'site', '保存站点昵称', '站点昵称已更新',
      () => ({ SiteName: labelValue(site.input) }),
      data => { site.input.value = data.SiteName || ''; });
    panel.fields.prepend(site.row, node('small', '', '显示在登录页和导航栏。留空恢复「随行助手」。'));
  }

  function usernameEditor(view) {
    const name = field('username', '登录用户名', view.ctx.state.User.Name, '2–40 个字符');
    const password = field('password', '当前密码', '', '输入密码确认修改', 'password');
    name.input.required = password.input.required = true;
    name.input.maxLength = 40;
    const panel = editor(view, 'username', '修改用户名', '登录用户名已修改，下次请使用新用户名登录。', () => {
      const Name = name.input.value.trim();
      const Password = password.input.value;
      password.input.value = '';
      if (!/^[a-zA-Z0-9_\p{Script=Han}.-]{2,40}$/u.test(Name)) {
        throw new Error('用户名限 2–40 个汉字、英文字母、数字、点、横线或下划线。');
      }
      return { Name, Password };
    }, data => {
      name.input.value = data.User.Name;
      view.profileName(data.User.Name);
    });
    panel.fields.prepend(name.row, node('small', '', '修改后，请用新用户名和原密码登录。'), password.row);
  }

  // Decode a local raster image directly. Neither a URL nor the original file
  // is sent to the server. Only the rendered crop is encoded on submission.
  async function readPhoto(file) {
    if (!file.size || file.size > 10 * 1024 * 1024) throw new Error('请选择不超过 10 MB 的图片。');
    const header = String.fromCharCode(...new Uint8Array(await file.slice(0, 12).arrayBuffer()));
    if (!header.startsWith('\xff\xd8\xff') && !header.startsWith('\x89PNG\r\n\x1a\n') &&
        !(header.startsWith('RIFF') && header.slice(8) === 'WEBP')) {
      throw new Error('请选择 JPG、PNG 或 WebP 图片。');
    }
    let image;
    try {
      image = await createImageBitmap(file);
    } catch {
      throw new Error('无法读取这张图片，请换一张 JPG、PNG 或 WebP 图片。');
    }
    if (image.width * image.height > 32000000 || Math.max(image.width, image.height) > 8192) {
      image.close();
      throw new Error('图片分辨率过高，请先缩小图片。');
    }
    return image;
  }

  function compress(canvas) {
    for (const quality of [0.9, 0.8, 0.7, 0.6, 0.5, 0.4]) {
      const src = canvas.toDataURL('image/jpeg', quality);
      // The last unpadded base64 group can exceed 20 KiB by one byte.
      if (src.startsWith(jpegPrefix) && src.length - jpegPrefix.length < maxEncoded) return src;
    }
    throw new Error('头像无法压缩到 20 KiB 以内，请换一张图片。');
  }

  function profileEditor(view) {
    let username = view.ctx.state.User.Name;
    let nickname = view.ctx.state.Nickname || '';
    let avatar = view.ctx.state.Avatar || '';
    let image, drag, x, y, size;
    let removing = false;
    const name = field('nickname', '显示昵称', nickname, username);
    const file = node('input');
    file.type = 'file';
    file.accept = 'image/jpeg,image/png,image/webp';
    file.hidden = true;
    const photo = node('div', 'identity-photo');
    const preview = node('span', 'identity-preview');
    const tools = node('div', 'identity-tools');
    const actions = node('div', 'row');
    const upload = button('上传头像');
    const remove = button('移除头像', 'text danger');
    const cancel = button('取消裁切', 'text');
    const hint = node('small', '', 'JPG、PNG 或 WebP，最大 10 MB。只上传裁切后的小图。');
    const crop = node('div', 'identity-crop');
    const canvas = node('canvas');
    canvas.width = canvas.height = side;
    canvas.tabIndex = 0;
    canvas.setAttribute('aria-label', '裁切预览，拖动图片或用方向键调整位置');
    const zoomLabel = node('label', '', '缩放');
    const zoom = node('input');
    Object.assign(zoom, { type: 'range', min: '1', max: '4', step: '0.05', value: '1' });
    zoomLabel.append(zoom);
    crop.append(zoomLabel, node('small', '', '拖动图片或用方向键调整位置。'));
    actions.append(upload, remove, cancel);
    tools.append(actions, hint, crop, file);
    photo.append(preview, canvas, tools);

    const panel = editor(view, 'profile', '保存个人资料', '个人资料已保存', () => {
      const body = {};
      const next = labelValue(name.input);
      if (next !== nickname) body.Nickname = next;
      if (image) body.Avatar = compress(canvas);
      else if (removing) body.Avatar = '';
      if (!Object.keys(body).length) throw new Error('请先修改昵称或头像。');
      return body;
    }, data => {
      nickname = data.Nickname || '';
      avatar = data.Avatar || '';
      name.input.value = nickname;
      resetPhoto();
    });
    panel.fields.prepend(photo, name.row, node('small', '', '最多 32 个字符。留空时显示登录用户名。'));

    function update() {
      preview.hidden = hint.hidden = !!image;
      canvas.hidden = crop.hidden = !image;
      photo.classList.toggle('is-cropping', !!image);
      upload.textContent = image ? '重新选择' : avatar && !removing ? '更换头像' : '上传头像';
      cancel.hidden = !image && !removing;
      cancel.textContent = removing ? '撤销移除' : '取消裁切';
      remove.hidden = !avatar || removing || !!image;
      panel.save.disabled = !image && !removing && name.input.value.trim() === nickname;
      portrait(preview, name.input.value.trim() || username, removing ? '' : avatar);
    }

    function releasePhoto() {
      image?.close();
      image = drag = null;
      canvas.width = side;
      file.value = '';
    }

    function resetPhoto() {
      releasePhoto();
      removing = false;
      panel.error.textContent = '';
      update();
    }

    function draw() {
      if (!image) return;
      size = Math.min(image.width, image.height) / zoom.valueAsNumber;
      x = Math.max(size / 2, Math.min(image.width - size / 2, x));
      y = Math.max(size / 2, Math.min(image.height - size / 2, y));
      const ctx = canvas.getContext('2d');
      ctx.imageSmoothingQuality = 'high';
      ctx.fillStyle = '#fff';
      ctx.fillRect(0, 0, side, side);
      ctx.drawImage(image, x - size / 2, y - size / 2, size, size, 0, 0, side, side);
    }

    upload.onclick = () => file.click();
    file.onchange = async () => {
      const selected = file.files[0];
      file.value = '';
      if (!selected || active !== view) return;
      panel.error.textContent = '';
      panel.fields.disabled = true;
      upload.textContent = '正在读取…';
      try {
        const next = await readPhoto(selected);
        if (active !== view) return next.close();
        releasePhoto();
        image = next;
        removing = false;
        x = image.width / 2;
        y = image.height / 2;
        zoom.value = '1';
        draw();
      } catch (err) {
        if (active === view) panel.error.textContent = err.message || '图片处理失败。';
      } finally {
        if (active === view) {
          panel.fields.disabled = false;
          update();
        }
      }
    };
    cancel.onclick = resetPhoto;
    remove.onclick = () => { removing = true; update(); };
    zoom.oninput = draw;
    canvas.onpointerdown = event => {
      if (!event.isPrimary || event.button !== 0 || panel.fields.disabled) return;
      canvas.setPointerCapture(event.pointerId);
      drag = event;
    };
    canvas.onlostpointercapture = () => { drag = null; };
    canvas.onpointermove = event => {
      if (!drag || drag.pointerId !== event.pointerId || panel.fields.disabled) return;
      const scale = size / canvas.getBoundingClientRect().width;
      x -= (event.clientX - drag.clientX) * scale;
      y -= (event.clientY - drag.clientY) * scale;
      drag = event;
      draw();
    };
    canvas.onkeydown = event => {
      if (panel.fields.disabled || !['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(event.key)) return;
      event.preventDefault();
      const step = size / (event.shiftKey ? 8 : 40);
      if (event.key === 'ArrowLeft') x += step;
      if (event.key === 'ArrowRight') x -= step;
      if (event.key === 'ArrowUp') y += step;
      if (event.key === 'ArrowDown') y -= step;
      draw();
    };
    view.releasePhoto = releasePhoto;
    view.profileName = value => { username = name.input.placeholder = value; update(); };
    name.input.oninput = update;
    update();
  }

  function unmount() {
    if (!active) return;
    const view = active;
    active = null;
    view.controller.abort();
    view.releasePhoto?.();
    for (const input of view.root.querySelectorAll('input')) input.value = '';
    view.root.replaceChildren();
  }

  function mount(root, ctx) {
    unmount();
    root.replaceChildren();
    const user = ctx.state?.User;
    const site = root.id === 'site-editor';
    if (!user || (site && !user.Admin)) return;
    const view = { root, ctx, id: user.ID, admin: user.Admin, controller: new AbortController() };
    active = view;
    if (site) siteEditor(view);
    else {
      profileEditor(view);
      usernameEditor(view);
    }
  }

  window.SuiIdentity = { title, paint, mount, unmount };
})();
