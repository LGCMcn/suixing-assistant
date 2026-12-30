import 'package:flutter/material.dart';
import 'package:flutter/services.dart' show TextInputFormatter;

import '../bridge.dart';
import '../src/secret_input.dart';
import 'settings/validation.dart';

part 'settings/connections.dart';
part 'settings/forms.dart';

class SettingsScreen extends StatelessWidget {
  const SettingsScreen({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  Widget build(BuildContext context) {
    final owner = bridge.state['User']?['ID'] as int?;
    // Unmount drafts and outstanding callbacks on an account change.
    return _SettingsSession(key: ValueKey(owner), bridge: bridge, owner: owner);
  }
}

extension on Json {
  String text(String key) => this[key] as String? ?? '';
  List<String> get models => (this['Models'] as List? ?? const [])
      .whereType<String>()
      .where(validModel)
      .toSet()
      .toList();
}

enum _Section {
  model('模型'), cloud('云连接'), account('账号');

  const _Section(this.title);
  final String title;
}

enum _View { overview, edit, choose, password }

class _SettingsSession extends StatefulWidget {
  const _SettingsSession({super.key, required this.bridge, required this.owner});

  final AppBridge bridge;
  final int? owner;

  @override
  State<_SettingsSession> createState() => _SettingsSessionState();
}

class _SettingsSessionState extends State<_SettingsSession> {
  _Section _section = _Section.model;
  _View _view = _View.overview;
  String _target = '';
  bool _busy = false;
  bool _stale = false;
  bool _signedOut = false;

  AppBridge get _bridge => widget.bridge;
  Json get _state => _bridge.state;
  bool get _current => mounted && !_signedOut && _state['User']?['ID'] == widget.owner;
  bool get _cloud => _section == _Section.cloud;

  void _open(_View view, [String id = '']) {
    if (_busy || !_current) return;
    FocusScope.of(context).unfocus();
    setState(() {
      _view = view;
      _target = id;
    });
  }

  Future<void> _refresh({String? success, bool signOut = false}) async {
    if (!mounted || (success == null && _busy)) return;
    setState(() => _busy = true);
    var refreshed = false;
    try {
      await _bridge.refresh();
      refreshed = true;
    } catch (_) {
      // A completed write must never be replayed just because state failed.
    }
    if (!mounted) return;
    setState(() {
      _busy = false;
      _stale = !refreshed;
    });
    if (signOut || _state['User'] == null) {
      if (signOut && success != null) _bridge.notify(success);
      _bridge.navigate('auth');
    } else if (_current) {
      if (!refreshed) {
        _bridge.notify(success == null ? '刷新失败，请重试。' : '$success 刷新失败，请手动刷新。');
      } else if (success != null) {
        _bridge.notify(success);
      }
    }
  }

  Future<void> _write(String path, Json body) async {
    if (_busy || !_current || widget.owner == null) return;
    FocusScope.of(context).unfocus();
    setState(() => _busy = true);
    final signOut = path == 'password' || path == 'logout';
    try {
      final result = await _bridge.api(path, body);
      final saved = result is Json && (path == 'profiles/save'
          ? result.text('ID').isNotEmpty
          : result['ok'] == true);
      if (!saved) throw const FormatException();
    } catch (_) {
      if (!_current) return;
      setState(() => _busy = false);
      _bridge.notify(switch (path) {
        'password' => '修改失败，请检查原密码和网络。',
        'profiles/save' => '未能确认保存，请检查名称是否重复或刷新连接。',
        'logout' => '未能退出，请检查网络后重试。',
        _ => '操作未完成，请刷新后重试。',
      });
      return;
    }
    if (!mounted || (!_current && !(signOut && _state['User'] == null))) return;
    setState(() {
      _view = _View.overview;
      _target = '';
      _signedOut = signOut;
    });
    await _refresh(
      success: switch (path) {
        'profiles/save' => '连接已保存。',
        'profiles/select' => _cloud ? '已更新默认云连接。' : '已更新默认模型。',
        'profiles/delete' => '已删除连接。',
        'password' => '密码已修改，请重新登录。',
        _ => '已退出登录。',
      },
      signOut: signOut,
    );
  }

  Future<void> _delete(Json profile) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        scrollable: true,
        title: const Text('删除连接？'),
        content: Text('将删除「${profile.text('Label')}」和对应凭据，无法恢复。'),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context), child: const Text('取消')),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: Theme.of(context).colorScheme.error),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('确认删除'),
          ),
        ],
      ),
    );
    if (confirmed == true && _current) {
      await _write('profiles/delete', {'ID': profile['ID']});
    }
  }

  String get _title => switch (_view) {
    _View.overview => '设置',
    _View.edit => _target.isEmpty ? '添加连接' : '编辑连接',
    _View.choose => '选择默认模型',
    _View.password => '修改密码',
  };

  @override
  Widget build(BuildContext context) {
    final user = _state['User'] as Json?;
    final signedIn = user != null && _current && user['Disabled'] != true;
    final detail = signedIn && _view != _View.overview;
    return PopScope(
      canPop: !detail && !_busy,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop && detail && !_busy) _open(_View.overview);
      },
      child: Scaffold(
        resizeToAvoidBottomInset: true,
        appBar: AppBar(
          automaticallyImplyLeading: false,
          title: Text(detail ? _title : '设置'),
          leading: !signedIn ? null : IconButton(
            tooltip: detail ? '取消' : '返回对话',
            icon: Icon(detail ? Icons.close : Icons.arrow_back),
            onPressed: _busy ? null : () {
              if (detail) {
                _open(_View.overview);
              } else {
                _bridge.navigate('chat');
              }
            },
          ),
          actions: [
            if (signedIn && !detail)
              IconButton(
                tooltip: '刷新',
                icon: const Icon(Icons.refresh),
                onPressed: _busy ? null : () => _refresh(),
              ),
          ],
          bottom: _busy ? const PreferredSize(
            preferredSize: Size.fromHeight(4),
            child: LinearProgressIndicator(),
          ) : null,
        ),
        body: SafeArea(
          top: false,
          child: Align(
            alignment: Alignment.topCenter,
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 640),
              child: AbsorbPointer(
                absorbing: _busy,
                child: signedIn ? _content(user) : Center(
                  child: FilledButton(
                    onPressed: () => _bridge.navigate('auth'),
                    child: const Text('前往登录'),
                  ),
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }

  Widget _content(Json user) {
    if (_view == _View.password) {
      return _PasswordForm(onSave: (body) => _write('password', body));
    }
    final providers = <String, Json>{
      for (final p in (_state['Providers'] as List? ?? const []).whereType<Json>())
        if (p['Kind'] == _section.name && p.text('ID').isNotEmpty) p.text('ID'): p,
    };
    final all = (_state['Profiles'] as List? ?? const []).whereType<Json>();
    final profiles = all.where((p) => providers.containsKey(p['Provider'])).toList();
    final target = profiles.where((p) => p['ID'] == _target).firstOrNull;
    if (_view == _View.edit || _view == _View.choose) {
      if (providers.isEmpty || (_target.isNotEmpty && target == null)) {
        return const Center(child: Text('连接或服务商已变更，请返回刷新。'));
      }
      if (_view == _View.edit) {
        return _ConnectionForm(
          bridge: _bridge,
          providers: providers,
          profile: target,
          cloud: _cloud,
          onSave: (body) => _write('profiles/save', body),
        );
      }
      return _ModelPicker(
        profile: target!,
        onSelect: (model) => _write('profiles/select', {'ID': _target, 'Model': model}),
      );
    }

    return ListView(
      key: ValueKey(_section),
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 32),
      children: [
        Row(children: [
          for (final section in _Section.values)
            Expanded(child: Semantics(
              selected: _section == section,
              child: TextButton(
                style: _section == section ? TextButton.styleFrom(
                  backgroundColor: Theme.of(context).colorScheme.secondaryContainer,
                  foregroundColor: Theme.of(context).colorScheme.onSecondaryContainer,
                ) : null,
                onPressed: () => setState(() => _section = section),
                child: Text(section.title, textAlign: TextAlign.center),
              ),
            )),
        ]),
        const SizedBox(height: 16),
        if (_section == _Section.account) ...[
          _Summary(
            icon: Icons.person_outline,
            label: user['Admin'] == true ? '管理员' : '普通用户',
            title: user.text('Name'),
            subtitle: '账号 ID · ${widget.owner}',
          ),
          const SizedBox(height: 16),
          ListTile(
            leading: const Icon(Icons.lock_outline),
            title: const Text('修改密码'),
            subtitle: const Text('修改后所有设备都需重新登录'),
            trailing: const Icon(Icons.chevron_right),
            onTap: () => _open(_View.password),
          ),
          const Divider(),
          ListTile(
            leading: const Icon(Icons.logout),
            title: const Text('退出登录'),
            subtitle: const Text('仅退出当前设备'),
            onTap: () => _write('logout', {}),
          ),
        ] else if (_stale) ...[
          const Text('连接状态待更新，请刷新后再操作。'),
          OutlinedButton(onPressed: () => _refresh(), child: const Text('重新获取连接')),
        ] else ..._connections(profiles, providers, all.length),
      ],
    );
  }

  Iterable<Widget> _connections(List<Json> profiles, Map<String, Json> providers, int total) sync* {
    final selected = profiles.where((p) => p['Default'] == true).firstOrNull;
    yield _Summary(
      icon: _cloud ? Icons.cloud_outlined : Icons.auto_awesome_outlined,
      label: _cloud ? '默认云连接' : '默认模型',
      title: selected == null ? '尚未设置' : selected.text(_cloud ? 'Label' : 'Selected'),
      subtitle: selected == null
          ? (_cloud ? '仅保存访问凭据，不会创建云服务器。' : '添加连接后，可为新对话选择模型。')
          : selected.text(_cloud ? 'Region' : 'Label'),
    );
    yield const SizedBox(height: 16);
    if (providers.isEmpty) {
      yield const Text('暂没有可用的服务商，请刷新或联系管理员。');
    } else if (total >= 64) {
      yield const Text('账号已达 64 条连接上限。');
    } else {
      yield FilledButton.icon(
        icon: const Icon(Icons.add),
        onPressed: () => _open(_View.edit),
        label: Text(_cloud ? '添加云连接' : '添加模型连接'),
      );
    }
    for (final profile in profiles) {
      final id = profile.text('ID');
      yield _ProfileCard(
        profile: profile,
        provider: providers[profile['Provider']]!,
        onEdit: () => _open(_View.edit, id),
        onDelete: () => _delete(profile),
        onChoose: () {
          if (_cloud) {
            _write('profiles/select', {'ID': id, 'Model': ''});
          } else {
            _open(_View.choose, id);
          }
        },
      );
    }
  }
}
