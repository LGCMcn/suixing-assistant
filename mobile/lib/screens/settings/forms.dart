part of '../settings_screen.dart';

Widget _field(
  String label,
  TextEditingController controller, {
  bool private = false,
  bool multiline = false,
  bool url = false,
  String? hint,
  ValueChanged<String>? onChanged,
}) {
  TextField buildField(bool showCursor, List<TextInputFormatter>? formatters) => TextField(
    showCursor: showCursor,
    inputFormatters: formatters,
    controller: controller,
    decoration: InputDecoration(
      labelText: label,
      hintText: hint,
      border: const OutlineInputBorder(),
      alignLabelWithHint: multiline,
    ),
    minLines: multiline ? 3 : 1,
    maxLines: multiline ? 6 : 1,
    keyboardType: private ? TextInputType.visiblePassword
        : url ? TextInputType.url
        : multiline ? TextInputType.multiline : TextInputType.text,
    obscureText: private,
    autocorrect: false,
    enableSuggestions: false,
    enableIMEPersonalizedLearning: false,
    autofillHints: null,
    smartDashesType: SmartDashesType.disabled,
    smartQuotesType: SmartQuotesType.disabled,
    onChanged: onChanged,
  );
  return private ? SecretInput(buildField) : buildField(true, null);
}

Widget _dropdown(
  String label,
  String selected,
  Map<String, String> options,
  ValueChanged<String> choose,
) {
  return InputDecorator(
    decoration: InputDecoration(labelText: label, border: const OutlineInputBorder()),
    child: DropdownButtonHideUnderline(
      child: DropdownButton<String>(
        value: selected,
        isExpanded: true,
        isDense: true,
        itemHeight: null,
        items: [
          for (final item in options.entries)
            DropdownMenuItem(
              value: item.key,
              child: Text(item.value, maxLines: 1, overflow: TextOverflow.ellipsis),
            ),
        ],
        onChanged: (value) {
          if (value != null && value != selected) choose(value);
        },
      ),
    ),
  );
}

class _FormBody extends StatelessWidget {
  const _FormBody({
    required this.fields,
    required this.error,
    required this.submit,
    required this.onSubmit,
  });

  final List<Widget> fields;
  final String? error;
  final String submit;
  final VoidCallback? onSubmit;

  @override
  Widget build(BuildContext context) {
    return SingleChildScrollView(
      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
      padding: const EdgeInsets.fromLTRB(20, 12, 20, 32),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          for (final field in fields)
            Padding(padding: const EdgeInsets.only(bottom: 16), child: field),
          if (error != null)
            Semantics(
              liveRegion: true,
              child: Padding(
                padding: const EdgeInsets.only(bottom: 12),
                child: Text(error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
              ),
            ),
          FilledButton(onPressed: onSubmit, child: Text(submit)),
        ],
      ),
    );
  }
}

class _PasswordForm extends StatefulWidget {
  const _PasswordForm({required this.onSave});
  final ValueChanged<Json> onSave;

  @override
  State<_PasswordForm> createState() => _PasswordFormState();
}

class _PasswordFormState extends State<_PasswordForm> {
  final _old = TextEditingController();
  final _next = TextEditingController();
  final _repeat = TextEditingController();
  String? _error;

  @override
  void dispose() {
    _old.dispose();
    _next.dispose();
    _repeat.dispose();
    super.dispose();
  }

  void _save() {
    final error = passwordError(_old.text, _next.text, _repeat.text);
    setState(() => _error = error);
    if (error != null) return;
    widget.onSave({'Old': _old.text, 'New': _next.text});
    _old.clear();
    _next.clear();
    _repeat.clear();
  }

  @override
  Widget build(BuildContext context) {
    return _FormBody(
      fields: [
        const Text('修改后，所有设备都将退出登录。新密码至少 12 个字符，最多 512 字节。'),
        _field('原密码', _old, private: true),
        _field('新密码', _next, private: true),
        _field('确认新密码', _repeat, private: true),
      ],
      error: _error,
      submit: '修改密码并退出',
      onSubmit: _save,
    );
  }
}

class _ConnectionForm extends StatefulWidget {
  const _ConnectionForm({
    required this.bridge,
    required this.providers,
    required this.profile,
    required this.cloud,
    required this.onSave,
  });

  final AppBridge bridge;
  final Map<String, Json> providers;
  final Json? profile;
  final bool cloud;
  final ValueChanged<Json> onSave;

  @override
  State<_ConnectionForm> createState() => _ConnectionFormState();
}

class _ConnectionFormState extends State<_ConnectionForm> {
  final _label = TextEditingController();
  final _endpoint = TextEditingController();
  final _region = TextEditingController();
  final _models = TextEditingController();
  // Write-only inputs are deliberately never initialized from state.
  final _access = TextEditingController();
  final _secret = TextEditingController();
  late String _provider;
  late String _protocol;
  String? _error;
  bool _reading = false;
  List<String>? _catalog;
  bool _more = false;

  Json? get _saved => widget.profile;
  bool get _cloud => widget.cloud;
  String get _url => baseUrl(_endpoint.text);
  String get _area => _cloud ? _region.text.trim() : '';
  bool get _changed => _saved == null ||
      _url != _saved!['Endpoint'] ||
      _protocol != _saved!['Protocol'] ||
      _area != _saved!['Region'];
  bool get _canRead => !_cloud && _saved?['CanList'] == true;
  bool get _useSaved => !_changed && _secret.text.isEmpty;

  @override
  void initState() {
    super.initState();
    final saved = _saved;
    _provider = saved?.text('Provider') ?? widget.providers.keys.first;
    _initialize(saved ?? widget.providers[_provider]!);
    if (saved != null) {
      _label.text = saved.text('Label');
      _models.text = saved.models.join('\n');
    }
  }

  void _initialize(Json source) {
    _endpoint.text = source.text('Endpoint');
    _region.text = source.text('Region');
    _protocol = source.text('Protocol');
  }

  @override
  void dispose() {
    for (final field in [_label, _endpoint, _region, _models, _access, _secret]) {
      field.dispose();
    }
    super.dispose();
  }

  void _switchProvider(String value) {
    setState(() {
      _provider = value;
      _initialize(widget.providers[value]!);
      _models.clear();
      _access.clear();
      _secret.clear();
      _error = null;
    });
  }

  void _invalidate(String _) {
    setState(() {
      _catalog = null;
      _error = null;
    });
  }

  Future<void> _readModels() async {
    if (_reading || !_canRead || !_useSaved) return;
    FocusScope.of(context).unfocus();
    setState(() {
      _reading = true;
      _error = null;
      _catalog = null;
    });
    try {
      final result = await widget.bridge.api('profiles/models', {'ID': _saved!['ID']});
      if (!mounted || !_canRead || !_useSaved) return;
      if (result is! Json || result['Models'] is! List) throw const FormatException();
      setState(() {
        _catalog = result.models;
        _more = result['More'] == true;
      });
    } catch (_) {
      if (mounted) setState(() => _error = '读取失败，请检查已保存的连接或手填模型 ID。');
    } finally {
      if (mounted) setState(() => _reading = false);
    }
  }

  void _add(String id) {
    final chosen = modelIds(_models.text);
    if (chosen.contains(id)) return;
    if (chosen.length >= 96) {
      setState(() => _error = '每条连接最多保存 96 个模型。');
      return;
    }
    setState(() {
      _models.text = [...chosen, id].join('\n');
      _error = null;
    });
  }

  void _save() {
    final label = _label.text.trim();
    final models = _cloud ? <String>[] : modelIds(_models.text);
    final error = connectionError(
      label: label,
      endpoint: _url,
      protocol: _protocol,
      region: _area,
      models: models,
      access: _access.text,
      secret: _secret.text,
      cloud: _cloud,
      requireKeys: _changed,
    );
    setState(() => _error = error);
    if (error != null) return;
    widget.onSave({
      'ID': _saved?.text('ID') ?? '',
      'Provider': _provider,
      'Label': label,
      'Endpoint': _url,
      'Protocol': _protocol,
      'Region': _area,
      'Models': models,
      'AccessID': _cloud ? _access.text : '',
      'Secret': _secret.text,
    });
  }

  Iterable<Widget> _modelFields() sync* {
    final chosen = modelIds(_models.text).toSet();
    yield _field('模型 ID', _models, multiline: true, hint: '每行一个，或用逗号分隔',
      onChanged: (_) => setState(() => _error = null));
    if (_saved?['Default'] == true && !chosen.contains(_saved!['Selected'])) {
      yield const Text('移除当前模型后，保存会清除默认模型。');
    }
    if (_saved == null) {
      yield const Text('可先留空。保存后，支持在线读取的连接可在编辑时添加模型。');
      return;
    }
    if (!_canRead) {
      yield const Text('此连接仅支持手填模型。');
      return;
    }
    yield OutlinedButton.icon(
      icon: const Icon(Icons.playlist_add),
      onPressed: !_useSaved || _reading ? null : _readModels,
      label: Text(_reading ? '正在读取…' : '读取模型列表'),
    );
    if (!_useSaved) {
      yield const Text('列表使用已保存的地址、协议和密钥。请先保存变更。');
    }
    final catalog = _catalog;
    if (catalog == null) return;
    if (_more) yield const Text('服务商仅返回部分列表，其余模型可手填。');
    if (catalog.isEmpty) {
      yield const Text('未返回可用模型，请手填模型 ID。');
      return;
    }
    yield const Text('点选加入，保存连接后生效。');
    yield ConstrainedBox(
      constraints: const BoxConstraints(maxHeight: 240),
      child: ListView.builder(
        primary: false,
        shrinkWrap: true,
        itemCount: catalog.length,
        itemBuilder: (context, index) {
          final id = catalog[index];
          final added = chosen.contains(id);
          return ListTile(
            title: Text(id),
            trailing: Icon(added ? Icons.check : Icons.add),
            enabled: !added,
            onTap: () => _add(id),
          );
        },
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final provider = widget.providers[_provider];
    if (provider == null) return const Center(child: Text('服务商已变更，请返回刷新。'));
    final cvm = _protocol == 'cvm';
    return _FormBody(
      error: _error,
      submit: '保存连接',
      onSubmit: _reading ? null : _save,
      fields: [
        if (_saved == null)
          _dropdown('服务商', _provider, {
            for (final p in widget.providers.values) p.text('ID'): p.text('Title'),
          }, _switchProvider)
        else
          Text('${provider.text('Title')} · 切换服务商请新建连接'),
        _field('连接名称', _label),
        if (_cloud)
          _field('地域 ID', _region, onChanged: _invalidate)
        else
          _dropdown('接口协议', _protocol, {
            if (!modelProtocols.contains(_protocol)) _protocol: '请选择协议',
            for (final protocol in modelProtocols) protocol: protocol,
          }, (value) {
            _protocol = value;
            _invalidate(value);
          }),
        _field('Base URL', _endpoint, url: true, hint: 'https://example.com/v1', onChanged: _invalidate),
        const Text('只填 HTTPS 基础地址，不含凭据、查询参数或接口后缀。'),
        if (_cloud)
          _field(cvm ? 'SecretId' : 'AccessKey ID', _access, private: true),
        _field(
          _cloud ? (cvm ? 'SecretKey' : 'AccessKey Secret') : 'API Key',
          _secret,
          private: true,
          onChanged: _invalidate,
        ),
        if (_saved != null)
          Text(_changed
              ? (_cloud ? '地址或地域已更改，请重填两项云凭据。' : '地址或协议已更改，请重填 API Key。')
              : (_cloud ? '两项同时留空保留原凭据，更新时需同时填写。' : 'API Key 留空保留原密钥。')),
        if (!_cloud) ..._modelFields(),
      ],
    );
  }
}
