import 'dart:async';

import 'package:flutter/material.dart';

import '../bridge.dart';

class AdminScreen extends StatelessWidget {
  const AdminScreen({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  Widget build(BuildContext context) {
    final id = _adminId(bridge.state);
    if (id == null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Text('需要管理员权限'),
            TextButton(
              onPressed: () => bridge.navigate('chat'),
              child: const Text('返回对话'),
            ),
          ],
        ),
      );
    }
    return _AdminPanel(
      key: ValueKey((bridge, id)),
      bridge: bridge,
      owner: id,
    );
  }
}

int? _adminId(Json state) {
  final user = state['User'];
  if (user is! Json || user['Admin'] != true || user['Disabled'] == true) {
    return null;
  }
  return user['ID'] is int ? user['ID'] as int : null;
}

class _AdminPanel extends StatefulWidget {
  const _AdminPanel({
    super.key,
    required this.bridge,
    required this.owner,
  });

  final AppBridge bridge;
  final int owner;

  @override
  State<_AdminPanel> createState() => _AdminPanelState();
}

class _AdminPanelState extends State<_AdminPanel> {
  static const _modes = {
    'invite': '仅限邀请',
    'closed': '关闭注册',
    'open': '开放注册',
  };

  AppBridge get _bridge => widget.bridge;
  bool get _active => mounted && _adminId(_bridge.state) == widget.owner;

  String? _mode;
  String? _draft;
  List<Json>? _users;
  bool _busy = false;
  String? _error;
  String? _code;
  DateTime? _expires;
  Timer? _expiryTimer;

  @override
  void initState() {
    super.initState();
    _setMode(_bridge.state);
    _run(_loadUsers);
  }

  @override
  void dispose() {
    _forgetCode();
    super.dispose();
  }

  void _forgetCode() {
    _expiryTimer?.cancel();
    _expiryTimer = null;
    _code = null;
    _expires = null;
  }

  void _setMode(Json state) {
    final mode = state['Mode'];
    _mode = _draft = _modes.containsKey(mode) ? mode as String : null;
    if (_mode != 'invite') _forgetCode();
  }

  Future<void> _run(Future<void> Function() task) async {
    if (!_active || _busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await task();
    } catch (_) {
      if (!_active) return;
      const message = '未能确认最新状态，请刷新后再操作。';
      setState(() => _error = message);
      _bridge.notify(message);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _loadUsers() async {
    final result = await _bridge.api('admin/users', {});
    if (!_active) return;
    if (result is! List) throw const FormatException();
    final users = result.cast<Json>();
    for (final user in users) {
      if (user['ID'] is! int ||
          user['Name'] is! String ||
          user['Admin'] is! bool ||
          user['Disabled'] is! bool) {
        throw const FormatException();
      }
    }
    setState(() => _users = users);
  }

  Future<void> _refresh() async {
    final state = await _bridge.refresh();
    if (!_active || _adminId(state) != widget.owner) return;
    setState(() => _setMode(state));
    await _loadUsers();
  }

  Future<bool> _confirm(String title, String detail, String action) async {
    final accepted = await showDialog<bool>(
      context: context,
      builder: (dialog) => AlertDialog(
        scrollable: true,
        title: Text(title),
        content: Text(detail),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialog, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(dialog, true),
            child: Text(action),
          ),
        ],
      ),
    );
    return accepted == true && _active;
  }

  Future<bool> _write(String path, Json body) async {
    if (!_active) return false;
    final result = await _bridge.api(path, body);
    if (!_active) return false;
    if (result is! Json || result['ok'] != true) {
      throw const FormatException();
    }
    return true;
  }

  Future<void> _saveMode() async {
    final mode = _draft;
    if (mode == null || mode == _mode) return;
    if (mode != 'invite') {
      final effect = mode == 'open' ? '任何人都可以注册。' : '新用户将无法注册。';
      if (!await _confirm('确认${_modes[mode]}？', '${effect}未使用的邀请码将全部失效。', '确认更改')) {
        return;
      }
    }
    if (!await _write('admin/policy', {'Mode': mode})) return;
    setState(() {
      _mode = mode;
      _forgetCode();
    });
    _bridge.notify('注册方式已保存');
    final state = await _bridge.refresh();
    if (_active && _adminId(state) == widget.owner) {
      setState(() => _setMode(state));
    }
  }

  Future<void> _invite() async {
    if (_mode != 'invite' || _code != null) return;
    final result = await _bridge.api('admin/invite', {});
    if (!_active) return;
    if (result is! Json || result['Code'] is! String || result['Expires'] is! int) {
      throw const FormatException();
    }
    final code = result['Code'] as String;
    final expiry = DateTime.fromMillisecondsSinceEpoch((result['Expires'] as int) * 1000);
    final remaining = expiry.difference(DateTime.now());
    if (code.isEmpty || remaining <= Duration.zero) throw const FormatException();
    setState(() {
      _code = code;
      _expires = expiry;
      _expiryTimer = Timer(remaining, () {
        if (mounted) setState(_forgetCode);
      });
    });
  }

  Future<void> _revoke() async {
    if (!await _confirm('撤销全部邀请码？', '所有未使用的邀请码将立即失效，已注册账号不受影响。', '确认撤销')) {
      return;
    }
    if (!await _write('admin/revoke', {})) return;
    setState(_forgetCode);
    _bridge.notify('已撤销全部未使用的邀请码');
  }

  Future<void> _changeStatus(Json user) async {
    final id = user['ID'];
    if (user['Admin'] != false || id == widget.owner) return;
    final disable = user['Disabled'] == false;
    if (disable && !await _confirm('停用账号？', '「${user['Name']}」将退出所有设备，重新启用后才能登录。', '确认停用')) {
      return;
    }
    if (!await _write('admin/status', {'ID': id, 'Disabled': disable})) return;
    setState(() {
      _users = [
        for (final item in _users!)
          if (item['ID'] == id) {...item, 'Disabled': disable} else item,
      ];
    });
    _bridge.notify(disable ? '账号已停用' : '账号已启用');
  }

  Widget _registration(BuildContext context) {
    final theme = Theme.of(context);
    final expiry = _expires;
    final blocked = _busy || _error != null;
    return Card(
      margin: EdgeInsets.zero,
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text('注册方式', style: theme.textTheme.titleMedium),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              children: [
                for (final entry in _modes.entries)
                  ChoiceChip(
                    label: Text(entry.value),
                    selected: _draft == entry.key,
                    onSelected: blocked ? null : (_) => setState(() => _draft = entry.key),
                  ),
              ],
            ),
            Text('当前设置 · ${_modes[_mode] ?? '未知，请刷新'}'),
            const SizedBox(height: 12),
            FilledButton(
              onPressed: blocked || _draft == null || _draft == _mode
                  ? null
                  : () => _run(_saveMode),
              child: const Text('保存注册方式'),
            ),
            if (_mode == 'invite') ...[
              const Divider(height: 32),
              Text('一次性邀请码', style: theme.textTheme.titleMedium),
              const SizedBox(height: 6),
              if (_code != null && expiry != null) ...[
                SelectableText(_code!, style: theme.textTheme.titleLarge),
                Text('有效期至 ${expiry.toString().substring(0, 16)}（本地时间）'),
                const Text('仅展示这一次，请长按复制。隐藏后无法找回。'),
                TextButton(
                  onPressed: () => setState(_forgetCode),
                  child: const Text('隐藏邀请码'),
                ),
              ] else
                OutlinedButton(
                  onPressed: blocked || _draft != _mode ? null : () => _run(_invite),
                  child: const Text('生成单次邀请码'),
                ),
              TextButton(
                onPressed: blocked ? null : () => _run(_revoke),
                child: const Text('撤销全部未用邀请码'),
              ),
            ],
          ],
        ),
      ),
    );
  }

  Widget _userTile(Json user) {
    final disabled = user['Disabled'] == true;
    final admin = user['Admin'] == true;
    final self = user['ID'] == widget.owner;
    return ListTile(
      key: ValueKey(user['ID']),
      contentPadding: const EdgeInsets.symmetric(horizontal: 4),
      title: Text(user['Name'] as String),
      subtitle: Text(
        '${admin ? '管理员' : '普通账号'} · ${disabled ? '已停用' : '已启用'}${self ? ' · 当前账号' : ''}',
      ),
      trailing: admin || self
          ? null
          : OutlinedButton(
              onPressed: _busy || _error != null ? null : () => _run(() => _changeStatus(user)),
              child: Text(disabled ? '启用' : '停用'),
            ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final users = _users;
    return Align(
      alignment: Alignment.topCenter,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 680),
        child: ListView.builder(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 32),
          itemCount: 1 + (users?.length ?? 0),
          itemBuilder: (context, index) {
            if (index > 0) return _userTile(users![index - 1]);
            return Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Row(
                  children: [
                    IconButton(
                      tooltip: '返回对话',
                      onPressed: () => _bridge.navigate('chat'),
                      icon: const Icon(Icons.arrow_back),
                    ),
                    Expanded(child: Text('账号管理', style: theme.textTheme.titleLarge)),
                    IconButton(
                      tooltip: '刷新账号管理',
                      onPressed: _busy ? null : () => _run(_refresh),
                      icon: const Icon(Icons.refresh),
                    ),
                  ],
                ),
                if (_busy) const LinearProgressIndicator(),
                if (_error != null)
                  Semantics(
                    liveRegion: true,
                    child: TextButton(
                      onPressed: _busy ? null : () => _run(_refresh),
                      child: Text('$_error 点击重试刷新'),
                    ),
                  ),
                const SizedBox(height: 12),
                _registration(context),
                const SizedBox(height: 24),
                Text('用户列表 · ${users?.length ?? '…'}', style: theme.textTheme.titleMedium),
                if (users != null && users.isEmpty) const Text('暂无用户'),
              ],
            );
          },
        ),
      ),
    );
  }
}
