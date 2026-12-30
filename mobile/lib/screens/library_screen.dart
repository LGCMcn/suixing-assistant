import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../bridge.dart';

const _memoryLimit = 2000;
const _fileLimit = 20 * 1024;

enum _View { list, detail, editor }

class LibraryScreen extends StatelessWidget {
  const LibraryScreen({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  Widget build(BuildContext context) {
    final user = bridge.state['User'];
    // Switching accounts or servers discards drafts and pending callbacks.
    return _Library(
      key: ValueKey((bridge, user is Json ? user['ID'] : null)),
      bridge: bridge,
    );
  }
}

class _Library extends StatefulWidget {
  const _Library({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  State<_Library> createState() => _LibraryState();
}

class _LibraryState extends State<_Library> {
  final _name = TextEditingController();
  final _text = TextEditingController();
  var _view = _View.list;
  bool _files = false;
  bool _busy = false;
  String? _error;
  List<Json> _items = [];
  Json? _selected;
  String _preview = '';

  String get _kind => _files ? '小文件' : '记忆';
  int get _limit => _files ? _fileLimit : _memoryLimit;

  @override
  void initState() {
    super.initState();
    _reload();
  }

  @override
  void dispose() {
    _name.dispose();
    _text.dispose();
    super.dispose();
  }

  void _reset() {
    _view = _View.list;
    _selected = null;
    _preview = '';
    _error = null;
    _name.clear();
    _text.clear();
  }

  void _back() {
    if (_view == _View.list) {
      widget.bridge.navigate('chat');
    } else if (!_busy) {
      FocusScope.of(context).unfocus();
      setState(_reset);
    }
  }

  Future<void> _run(Future<void> Function() action) async {
    if (_busy || !mounted) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await action();
    } on ApiException catch (error) {
      if (mounted) setState(() => _error = error.message);
    } catch (_) {
      if (mounted) setState(() => _error = '操作未完成，请稍后重试。');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _fetch() async {
    final data = await widget.bridge.api(
      _files ? 'files/list' : 'memory/list',
      {},
    );
    if (!mounted) return;
    final rows = data is Json ? data['Items'] : null;
    if (rows is! List) throw const ApiException('无法读取列表，请刷新重试。');
    final items = <Json>[];
    for (final item in rows) {
      if (item is! Json ||
          item['ID'] is! String ||
          (item['ID'] as String).isEmpty ||
          item['Updated'] is! int ||
          (item['Updated'] as int).abs() > 8640000000000 ||
          (_files
              ? item['Name'] is! String ||
                    item['Size'] is! int ||
                    item['SHA256'] is! String
              : item['Text'] is! String)) {
        throw const ApiException('资料格式不正确，请刷新重试。');
      }
      items.add(item);
    }
    setState(() => _items = items);
  }

  Future<void> _reload() => _run(_fetch);

  void _switch(bool files) {
    if (_busy || files == _files) return;
    setState(() {
      _files = files;
      _items = [];
      _reset();
    });
    _reload();
  }

  Future<void> _open(Json item) => _run(() async {
    String content;
    if (_files) {
      final data = await widget.bridge.api('files/read', {'ID': item['ID']});
      if (!mounted) return;
      if (data is! Json ||
          data['Name'] != item['Name'] ||
          data['SHA256'] != item['SHA256']) {
        throw const ApiException('文件信息已变更，请刷新后重新打开。');
      }
      final encoded = data['Data'];
      if (encoded is! String || encoded.length > ((_fileLimit + 2) ~/ 3) * 4) {
        throw const ApiException('文件数据无效或超过 20 KiB。');
      }
      try {
        final bytes = base64Decode(encoded);
        if (bytes.length > _fileLimit ||
            bytes.length != item['Size'] ||
            base64Encode(bytes) != encoded) {
          throw const ApiException('文件数据不完整，请刷新重试。');
        }
        content = utf8.decode(bytes);
      } on FormatException {
        throw const ApiException('无法预览此文件，请使用 UTF-8 文本文件。');
      }
    } else {
      content = item['Text'] as String;
    }
    setState(() {
      _selected = item;
      _preview = content;
      _view = _View.detail;
    });
  });

  void _edit([Json? item]) {
    if (_busy) return;
    setState(() {
      _selected = item;
      _name.clear();
      _text.text = item == null ? '' : item['Text'] as String;
      _preview = '';
      _error = null;
      _view = _View.editor;
    });
  }

  Future<void> _paste() => _run(() async {
    final selection = _text.selection;
    final clipboard = await Clipboard.getData(Clipboard.kTextPlain);
    if (!mounted) return;
    final value = clipboard?.text;
    if (value == null || value.isEmpty) {
      throw const ApiException('剪贴板中没有可粘贴的文本。');
    }
    final old = _text.text;
    final start = selection.isValid ? selection.start : old.length;
    final end = selection.isValid ? selection.end : old.length;
    _text.value = TextEditingValue(
      text: old.replaceRange(start, end, value),
      selection: TextSelection.collapsed(offset: start + value.length),
    );
  });

  Future<void> _copy() => _run(() async {
    await Clipboard.setData(ClipboardData(text: _preview));
    if (mounted) widget.bridge.notify('已复制到剪贴板');
  });

  Future<void> _afterWrite(String message) async {
    if (!mounted) return;
    // Once a write succeeds, retry only the list request.
    setState(() {
      _reset();
      _items = [];
    });
    widget.bridge.notify(message);
    await _fetch();
  }

  Future<void> _save() => _run(() async {
    final text = _text.text;
    final bytes = utf8.encode(text);
    final name = _name.text.trim();
    if (_files && name.isEmpty) throw const ApiException('请输入文件名。');
    if (text.isEmpty || (!_files && text.trim().isEmpty)) {
      throw const ApiException('请输入内容。');
    }
    if (bytes.length > _limit) {
      throw ApiException(_files ? '文件不能超过 20 KiB。' : '记忆不能超过 2000 字节。');
    }
    final Json body = _files
        ? {'Name': name, 'Data': base64Encode(bytes)}
        : {'ID': _selected?['ID'] ?? '', 'Text': text};
    if (utf8.encode(jsonEncode(body)).length > 32768) {
      throw const ApiException('请求过长，请缩短文件名。');
    }
    final result = await widget.bridge.api(
      _files ? 'files/put' : 'memory/save',
      body,
    );
    if (!mounted) return;
    if (result is! Json || result['ID'] is! String || result['ID'] == '') {
      throw const ApiException('无法确认保存结果，请返回列表刷新核对。');
    }
    await _afterWrite('已保存$_kind');
  });

  Future<void> _delete(Json item) async {
    if (_busy) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialog) => AlertDialog(
        title: Text(_files ? '删除这个文件？' : '删除这条记忆？'),
        content: Text(
          item[_files ? 'Name' : 'Text'] as String,
          maxLines: 4,
          overflow: TextOverflow.ellipsis,
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialog, false),
            child: const Text('取消'),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(dialog).colorScheme.error,
              foregroundColor: Theme.of(dialog).colorScheme.onError,
            ),
            onPressed: () => Navigator.pop(dialog, true),
            child: const Text('确认删除'),
          ),
        ],
      ),
    );
    if (!mounted || confirmed != true) return;
    await _run(() async {
      final result = await widget.bridge.api(
        _files ? 'files/delete' : 'memory/delete',
        {'ID': item['ID']},
      );
      if (result is! Json || result['ok'] != true) {
        throw const ApiException('无法确认删除结果，请刷新核对。');
      }
      await _afterWrite('已删除$_kind');
    });
  }

  String _metadata(Json item) {
    final seconds = item['Updated'] as int;
    final date = DateTime.fromMillisecondsSinceEpoch(seconds * 1000).toLocal();
    String two(int n) => n.toString().padLeft(2, '0');
    final time = '${date.year}-${two(date.month)}-${two(date.day)} '
        '${two(date.hour)}:${two(date.minute)}';
    return _files ? '${item['Size']} 字节  ·  $time' : time;
  }

  Widget _message() {
    return Semantics(
      liveRegion: true,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Text(
          _error!,
          style: TextStyle(color: Theme.of(context).colorScheme.error),
        ),
      ),
    );
  }

  Widget _list() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SegmentedButton<bool>(
          segments: const [
            ButtonSegment(
              value: false,
              icon: Icon(Icons.bookmark_outline),
              label: Text('记忆'),
            ),
            ButtonSegment(
              value: true,
              icon: Icon(Icons.description_outlined),
              label: Text('小文件'),
            ),
          ],
          showSelectedIcon: false,
          selected: {_files},
          onSelectionChanged: _busy ? null : (value) => _switch(value.first),
        ),
        const SizedBox(height: 12),
        Row(
          children: [
            Expanded(
              child: Text(
                '仅自己可见 · ${_items.length} 项',
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ),
            FilledButton.icon(
              onPressed: _busy ? null : () => _edit(),
              icon: const Icon(Icons.add),
              label: Text(_files ? '新建文本文件' : '新建记忆'),
            ),
          ],
        ),
        if (_error != null) _message(),
        const SizedBox(height: 8),
        Expanded(child: _entries()),
      ],
    );
  }

  Widget _entries() {
    if (_items.isEmpty) {
      if (_busy) return const Center(child: CircularProgressIndicator());
      if (_error != null) {
        return Center(
          child: OutlinedButton(onPressed: _reload, child: const Text('重试')),
        );
      }
      return Center(
        child: Text(_files ? '还没有文件，可粘贴文本保存。' : '还没有记忆，记录一条偏好吧。'),
      );
    }
    return RefreshIndicator(
      onRefresh: _reload,
      child: ListView.separated(
        key: ValueKey(_files),
        physics: const AlwaysScrollableScrollPhysics(),
        itemCount: _items.length,
        separatorBuilder: (_, _) => const Divider(height: 1),
        itemBuilder: (context, index) {
          final item = _items[index];
          return ListTile(
            contentPadding: EdgeInsets.zero,
            enabled: !_busy,
            title: Text(
              item[_files ? 'Name' : 'Text'] as String,
              maxLines: _files ? 1 : 3,
              overflow: TextOverflow.ellipsis,
            ),
            subtitle: Text(_metadata(item)),
            onTap: () => _open(item),
            trailing: IconButton(
              tooltip: '删除$_kind',
              onPressed: _busy ? null : () => _delete(item),
              icon: const Icon(Icons.delete_outline),
            ),
          );
        },
      ),
    );
  }

  Widget _detail() {
    final item = _selected!;
    final theme = Theme.of(context).textTheme;
    return ListView(
      children: [
        if (_files) Text(item['Name'] as String, style: theme.titleLarge),
        Text(_metadata(item), style: theme.bodySmall),
        if (_files)
          SelectableText(
            'SHA256  ${item['SHA256']}',
            style: theme.bodySmall,
          ),
        const Divider(height: 32),
        SelectableText(_preview),
        const SizedBox(height: 20),
        if (_error != null) _message(),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            if (!_files)
              FilledButton.icon(
                onPressed: _busy ? null : () => _edit(item),
                icon: const Icon(Icons.edit_outlined),
                label: const Text('编辑记忆'),
              ),
            OutlinedButton.icon(
              onPressed: _busy ? null : _copy,
              icon: const Icon(Icons.copy),
              label: const Text('复制内容'),
            ),
            if (widget.bridge is DraftBridge)
              OutlinedButton.icon(
                onPressed: _busy ? null : () => widget.bridge.composeDraft('chat', _preview),
                icon: const Icon(Icons.chat_outlined),
                label: const Text('带入对话草稿'),
              ),
            TextButton.icon(
              onPressed: _busy ? null : () => _delete(item),
              icon: const Icon(Icons.delete_outline),
              label: const Text('删除'),
            ),
          ],
        ),
      ],
    );
  }

  Widget _editor() {
    return ListView(
      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
      children: [
        if (_files) ...[
          TextField(
            controller: _name,
            readOnly: _busy,
            decoration: const InputDecoration(
              labelText: '文件名',
              hintText: '例如 笔记.txt',
              border: OutlineInputBorder(),
            ),
            textInputAction: TextInputAction.next,
          ),
          const SizedBox(height: 16),
        ],
        TextField(
          controller: _text,
          readOnly: _busy,
          minLines: 5,
          maxLines: 10,
          keyboardType: TextInputType.multiline,
          enableIMEPersonalizedLearning: false,
          decoration: InputDecoration(
            labelText: _files ? '文本内容' : '记忆内容',
            alignLabelWithHint: true,
            border: const OutlineInputBorder(),
          ),
        ),
        Row(
          children: [
            Expanded(
              child: ValueListenableBuilder<TextEditingValue>(
                valueListenable: _text,
                builder: (context, value, _) {
                  final count = utf8.encode(value.text).length;
                  return Text(
                    '$count / $_limit 字节 · UTF-8',
                    style: TextStyle(
                      color: count > _limit
                          ? Theme.of(context).colorScheme.error
                          : null,
                    ),
                  );
                },
              ),
            ),
            TextButton.icon(
              onPressed: _busy ? null : _paste,
              icon: const Icon(Icons.content_paste),
              label: const Text('粘贴'),
            ),
          ],
        ),
        if (_error != null) _message(),
        const SizedBox(height: 12),
        FilledButton(
          onPressed: _busy ? null : _save,
          child: const Text('保存'),
        ),
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    final inList = _view == _View.list;
    final title = switch (_view) {
      _View.list => '个人资料库',
      _View.detail => _files ? '查看文件' : '查看记忆',
      _View.editor when _files => '新建文本文件',
      _View.editor => _selected == null ? '新建记忆' : '编辑记忆',
    };
    return PopScope(
      canPop: false,
      onPopInvokedWithResult: (popped, _) {
        if (!popped) _back();
      },
      child: Scaffold(
        appBar: AppBar(
          title: Text(title),
          leading: IconButton(
            tooltip: inList ? '返回对话' : '返回资料库',
            onPressed: _busy && !inList ? null : _back,
            icon: const Icon(Icons.arrow_back),
          ),
          actions: [
            if (inList)
              IconButton(
                tooltip: '刷新列表',
                onPressed: _busy ? null : _reload,
                icon: const Icon(Icons.refresh),
              ),
          ],
        ),
        body: SafeArea(
          top: false,
          child: Align(
            alignment: Alignment.topCenter,
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 680),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(16, 4, 16, 12),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    SizedBox(
                      height: 3,
                      child: _busy ? const LinearProgressIndicator() : null,
                    ),
                    const SizedBox(height: 12),
                    Expanded(
                      child: switch (_view) {
                        _View.list => _list(),
                        _View.detail => _detail(),
                        _View.editor => _editor(),
                      },
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
