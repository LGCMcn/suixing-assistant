import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';

import '../bridge.dart';

class JobsScreen extends StatelessWidget {
  const JobsScreen({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  Widget build(BuildContext context) {
    final user = bridge.state['User'];
    return _JobsBody(
      key: ValueKey((bridge, user is Json ? user['ID'] : null)),
      bridge: bridge,
    );
  }
}

class _JobsBody extends StatefulWidget {
  const _JobsBody({super.key, required this.bridge});
  final AppBridge bridge;

  @override
  State<_JobsBody> createState() => _JobsBodyState();
}

const _statuses = {
  'queued': '排队中',
  'provisioning': '创建实例中',
  'running': '运行中',
  'reclaiming': '回收中',
  'done': '已完成',
  'failed': '失败',
  'canceled': '已取消',
  'attention': '回收需处理',
};
const _cancelable = {'queued', 'provisioning', 'running'};

String _text(dynamic value) => value is String ? value : '';

String _time(dynamic seconds) {
  if (seconds is! int || seconds <= 0 || seconds > 8640000000000) return '—';
  return DateTime.fromMillisecondsSinceEpoch(seconds * 1000)
      .toString()
      .split('.')
      .first;
}

String _money(dynamic fen) => fen is int && fen >= 0
    ? '¥${fen ~/ 100}.${(fen % 100).toString().padLeft(2, '0')}'
    : '—';

String _label(Json profile) {
  final label = _text(profile['Label']);
  final region = _text(profile['Region']);
  return [
    label.isEmpty ? profile['ID'] : label,
    if (region.isNotEmpty) region,
  ].join(' · ');
}

String _message(Object error) =>
    error is ApiException ? error.message : '请求未完成，请刷新核对任务状态。';

class _JobsBodyState extends State<_JobsBody> {
  AppBridge get _bridge => widget.bridge;
  final _command = TextEditingController();
  Timer? _poll;
  Json _config = {};
  List<Json> _items = [];
  String? _selected;
  String? _error;
  bool _loading = false;
  bool _sending = false;
  // A lost reply must not turn the same confirmed request into a second job.
  ({String profile, String command, String id})? _pending;

  bool get _busy => _loading || _sending;
  // Turning off new purchases must leave cleanup available to the owner.
  bool get _canManage =>
      _config['Admin'] == true && _bridge.state['User']?['Admin'] == true;
  bool get _allowed => _canManage && _config['Enabled'] == true;

  Map<String, Json> get _profiles {
    final raw = _bridge.state['Profiles'];
    if (raw is! List) return {};
    return {
      for (final p in raw.whereType<Json>())
        if (p['Provider'] == 'tencent' &&
            p['Endpoint'] == 'https://cvm.tencentcloudapi.com' &&
            (p['Protocol'] == null || p['Protocol'] == 'cvm') &&
            _text(p['ID']).isNotEmpty)
          _text(p['ID']): p,
    };
  }

  @override
  void initState() {
    super.initState();
    _command.text = _bridge.consumeDraft();
    _load();
  }

  @override
  void dispose() {
    _poll?.cancel();
    _command.dispose();
    super.dispose();
  }

  void _schedule() {
    _poll?.cancel();
    if (_items.any(
      (item) =>
          _cancelable.contains(item['Status']) ||
          item['Status'] == 'reclaiming',
    )) {
      _poll = Timer(const Duration(seconds: 6), _load);
    }
  }

  Future<void> _load({bool profiles = false}) async {
    if (_busy || !mounted) return;
    _poll?.cancel();
    setState(() => _loading = true);
    try {
      if (profiles) await _bridge.refresh();
      if (!mounted) return;
      final config = await _bridge.api('jobs/config', {});
      if (!mounted) return;
      if (config is! Json) throw const FormatException();
      final response = config['Admin'] == true && _bridge.state['User']?['Admin'] == true
          ? await _bridge.api('jobs/list', {})
          : <String, dynamic>{'Items': []};
      if (!mounted) return;
      if (response is! Json || response['Items'] is! List) {
        throw const FormatException();
      }
      final available = _profiles;
      setState(() {
        _config = config;
        _items = (response['Items'] as List).whereType<Json>().toList();
        _error = null;
        if (_selected == null) {
          for (final p in available.values) {
            if (p['Default'] == true) _selected = p['ID'];
          }
        } else if (!available.containsKey(_selected)) {
          _selected = null;
        }
      });
      _schedule();
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _config = {};
        _error = _message(error);
      });
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  String? get _blocked {
    if (_config.isEmpty) return '尚未取得部署配置，禁止启动。';
    if (!_canManage) return '仅管理员可运行云任务。';
    if (!_allowed) return '当前部署未启用付费云任务。';
    final reserve = _config['ReserveFen'];
    final daily = _config['DailyFen'];
    final used = _config['UsedFen'];
    final minutes = _config['Minutes'];
    final price = double.tryParse(_text(_config['MaxPrice']));
    if (reserve is! int ||
        reserve <= 0 ||
        daily is! int ||
        daily <= 0 ||
        used is! int ||
        used < 0 ||
        minutes is! int ||
        minutes <= 0 ||
        price == null ||
        !price.isFinite ||
        price <= 0 ||
        [
          'Zone',
          'InstanceType',
          'ImageID',
        ].any((k) => _text(_config[k]).trim().isEmpty)) {
      return '运行配置或预算不完整，禁止启动。';
    }
    if (reserve > daily - used) return '今日剩余额度不足，无法启动。';
    if (_profiles.isEmpty) return '没有使用腾讯云 CVM 默认端点的连接。';
    return null;
  }

  Future<bool> _confirm(String title, String details, String action) async {
    FocusScope.of(context).unfocus();
    return await showDialog<bool>(
          context: context,
          barrierDismissible: false,
          builder: (dialog) => AlertDialog(
            scrollable: true,
            title: Text(title),
            content: Text(details),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(dialog, false),
                child: const Text('返回'),
              ),
              FilledButton(
                onPressed: () => Navigator.pop(dialog, true),
                child: Text(action),
              ),
            ],
          ),
        ) ==
        true;
  }

  String get _terms =>
      '执行方式 ${_config['Transport'] == 'ssh' ? 'SSH' : '腾讯云 TAT'}\n'
      '${_config['Zone']} · ${_config['InstanceType']}\n'
      '镜像 ${_config['ImageID']}\n'
      '竞价上限 ¥${_config['MaxPrice']}/小时 · 运行 ${_config['Minutes']} 分钟';

  Future<void> _start() async {
    final id = _selected;
    final profile = _profiles[id];
    final command = _command.text;
    if (_busy ||
        _blocked != null ||
        id == null ||
        profile == null ||
        command.trim().isEmpty ||
        utf8.encode(command).length > 4096)
      return;
    _poll?.cancel();
    setState(() => _sending = true);
    var reload = false;
    try {
      final confirmed = await _confirm(
        '确认付费运行？',
        '腾讯云 CVM · ${_label(profile)}\n$_terms\n'
            '本次预留 ${_money(_config['ReserveFen'])}，今日已用 ${_money(_config['UsedFen'])}'
            ' / ${_money(_config['DailyFen'])}。\n'
            '预算仅为本地估算，实际费用以云端账单为准。取消任务仍可能计费。\n\n'
            '将执行以下命令\n$command',
        '确认付费并启动',
      );
      if (!mounted || !confirmed) return;
      // Recheck terms after the dialog, without ever silently accepting a change.
      reload = true;
      await _bridge.refresh();
      if (!mounted) return;
      final fresh = await _bridge.api('jobs/config', {});
      if (!mounted) return;
      final current = _profiles[id];
      if (fresh is! Json ||
          current == null ||
          current['Region'] != profile['Region'] ||
          current['Label'] != profile['Label'] ||
          _blocked != null ||
          const [
            'Enabled',
            'Admin',
            'Transport',
            'Zone',
            'InstanceType',
            'ImageID',
            'MaxPrice',
            'Minutes',
            'ReserveFen',
            'DailyFen',
            'UsedFen',
          ].any((key) => fresh[key] != _config[key])) {
        _bridge.notify('配置、连接或预算已变化，请重新确认。');
        return;
      }
      final pending = _pending;
      final requestId =
          pending != null && pending.profile == id && pending.command == command
          ? pending.id
          : _bridge.newRequestId();
      _pending = (profile: id, command: command, id: requestId);
      final response = await _bridge.api('jobs/start', {
        'ProfileID': id,
        'Command': command,
        'RequestID': requestId,
        'Confirm': true,
      });
      if (!mounted) return;
      if (response is! Json || _text(response['ID']).isEmpty) {
        throw const FormatException();
      }
      _pending = null;
      _command.clear();
      _bridge.notify('云任务已提交，请查看历史状态。');
    } catch (error) {
      if (mounted) _bridge.notify('${_message(error)} 请先核对历史，避免重复付费。');
    } finally {
      if (mounted) {
        setState(() => _sending = false);
        if (reload) {
          await _load();
        } else {
          _schedule();
        }
      }
    }
  }

  Future<void> _manage(Json item) async {
    final retry = item['Status'] == 'attention';
    final id = _text(item['ID']);
    if (_busy ||
        !_canManage ||
        id.isEmpty ||
        (!retry && !_cancelable.contains(item['Status'])))
      return;
    _poll?.cancel();
    setState(() => _sending = true);
    try {
      final ok = await _confirm(
        retry ? '再次回收实例？' : '取消云任务？',
        '任务 $id\n${retry ? '只重试回收，不会重新运行命令。' : '已产生的费用仍需支付，请继续核对回收状态。'}',
        retry ? '确认回收' : '确认取消',
      );
      if (!mounted || !ok || !_canManage) return;
      final result = await _bridge.api(retry ? 'jobs/retry' : 'jobs/cancel', {
        'ID': id,
      });
      if (!mounted) return;
      if (result is! Json || result['ok'] != true)
        throw const FormatException();
      _bridge.notify('请求已提交，请核对回收状态。');
    } catch (error) {
      if (mounted) _bridge.notify(_message(error));
    } finally {
      if (mounted) {
        setState(() => _sending = false);
        await _load();
      }
    }
  }

  Widget _budget(BuildContext context) {
    final theme = Theme.of(context);
    final colors = theme.colorScheme;
    final used = _config['UsedFen'];
    final daily = _config['DailyFen'];
    final reserve = _config['ReserveFen'];
    final hasBudget = daily is int && daily > 0 && used is int && used >= 0;
    return Card(
      margin: EdgeInsets.zero,
      color: colors.primaryContainer,
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text('今日预算 · 本地估算', style: theme.textTheme.titleSmall),
            const SizedBox(height: 6),
            Text(
              '已用 ${_money(used)} / ${_money(daily)}',
              style: theme.textTheme.titleLarge,
            ),
            if (hasBudget) ...[
              const SizedBox(height: 12),
              LinearProgressIndicator(
                value: (used / daily).clamp(0.0, 1.0).toDouble(),
                semanticsLabel: '今日预算使用进度',
              ),
            ],
            const SizedBox(height: 10),
            Text('每次预留 ${_money(reserve)} · 以腾讯云账单为准'),
            if (_allowed) ...[const Divider(height: 24), Text(_terms)],
          ],
        ),
      ),
    );
  }

  Widget _composer(BuildContext context) {
    final profiles = _profiles;
    final selected = profiles.containsKey(_selected) ? _selected : null;
    final blocked = _blocked;
    final bytes = utf8.encode(_command.text).length;
    final tooLong = bytes > 4096;
    final canSubmit =
        !_busy &&
        blocked == null &&
        selected != null &&
        !tooLong &&
        _command.text.trim().isNotEmpty;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            Expanded(
              child: Text(
                '云任务',
                style: Theme.of(context).textTheme.headlineSmall,
              ),
            ),
            IconButton(
              tooltip: '刷新配置与历史',
              onPressed: _busy ? null : () => _load(profiles: true),
              icon: const Icon(Icons.refresh),
            ),
          ],
        ),
        const Text('仅在腾讯云竞价实例执行，NAS 不运行命令。'),
        const SizedBox(height: 16),
        if (_loading) const LinearProgressIndicator(),
        if (_canManage) _budget(context),
        if (_error != null || blocked != null && !_loading)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Text(
              _error ?? blocked!,
              style: TextStyle(color: Theme.of(context).colorScheme.error),
            ),
          ),
        if (_allowed) ...[
          const SizedBox(height: 16),
          InputDecorator(
            decoration: const InputDecoration(
              labelText: '腾讯云连接',
              border: OutlineInputBorder(),
            ),
            child: DropdownButtonHideUnderline(
              child: DropdownButton<String>(
                isDense: true,
                isExpanded: true,
                value: selected,
                hint: const Text('选择默认端点的连接', overflow: TextOverflow.ellipsis),
                items: [
                  for (final entry in profiles.entries)
                    DropdownMenuItem(
                      value: entry.key,
                      child: Text(
                        _label(entry.value),
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                ],
                onChanged: _busy
                    ? null
                    : (id) => setState(() => _selected = id),
              ),
            ),
          ),
          const SizedBox(height: 16),
          TextField(
            controller: _command,
            readOnly: _sending,
            autocorrect: false,
            enableSuggestions: false,
            smartQuotesType: SmartQuotesType.disabled,
            smartDashesType: SmartDashesType.disabled,
            minLines: 3,
            maxLines: 8,
            keyboardType: TextInputType.multiline,
            style: const TextStyle(fontFamily: 'monospace'),
            onChanged: (_) => setState(() {}),
            decoration: InputDecoration(
              labelText: '手动输入命令',
              hintText: '请勿输入密钥或密码',
              counterText: '$bytes / 4096 字节',
              errorText: tooLong ? '命令超过 4096 个 UTF-8 字节' : null,
              border: const OutlineInputBorder(),
            ),
          ),
          FilledButton.icon(
            onPressed: canSubmit ? _start : null,
            icon: const Icon(Icons.cloud_outlined),
            label: const Text('核对并启动'),
          ),
        ],
        const SizedBox(height: 24),
        Text('任务历史', style: Theme.of(context).textTheme.titleLarge),
        const SizedBox(height: 8),
        if (_items.isEmpty && !_loading)
          Text(_error == null ? '暂无任务' : '未能获取历史，请下拉刷新。'),
      ],
    );
  }

  Widget _history(BuildContext context, Json item) {
    final status = _text(item['Status']);
    final retry = status == 'attention';
    final id = _text(item['ID']);
    final colors = Theme.of(context).colorScheme;
    final issue = _text(item['Issue']);
    final output = _text(item['Output']);
    final command = _text(item['Command']);
    final instance = _text(item['InstanceID']);
    return Card(
      key: ValueKey(id),
      margin: const EdgeInsets.only(top: 10),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Wrap(
              alignment: WrapAlignment.spaceBetween,
              crossAxisAlignment: WrapCrossAlignment.center,
              spacing: 8,
              children: [
                Text(
                  _statuses[status] ?? '未知状态',
                  style: TextStyle(
                    color: retry || status == 'failed'
                        ? colors.error
                        : colors.primary,
                    fontWeight: FontWeight.bold,
                  ),
                ),
                Text('预留 ${_money(item['ReserveFen'])}'),
              ],
            ),
            const SizedBox(height: 8),
            Text(
              command,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontFamily: 'monospace'),
            ),
            const SizedBox(height: 6),
            Text(
              '更新于 ${_time(item['Updated'])}',
              style: Theme.of(context).textTheme.bodySmall,
            ),
            if (retry)
              Text('实例可能仍在计费，请核对并再次回收。', style: TextStyle(color: colors.error)),
            if (issue.isNotEmpty)
              SelectableText(issue, style: TextStyle(color: colors.error)),
            ExpansionTile(
              tilePadding: EdgeInsets.zero,
              childrenPadding: const EdgeInsets.only(bottom: 10),
              expandedCrossAxisAlignment: CrossAxisAlignment.stretch,
              title: const Text('详情与输出'),
              children: [
                SelectableText(
                  '任务 $id\n连接 ${_text(item['ProfileID'])}\n'
                  '实例 ${instance.isEmpty ? '—' : instance}\n创建于 ${_time(item['Created'])}',
                ),
                const Divider(),
                const Text('命令'),
                SelectableText(
                  command,
                  style: const TextStyle(fontFamily: 'monospace'),
                ),
                const SizedBox(height: 10),
                const Text('输出'),
                SelectableText(
                  output.isEmpty ? '暂无输出' : output,
                  style: const TextStyle(fontFamily: 'monospace'),
                ),
                if (output.isNotEmpty && _bridge is DraftBridge)
                  OutlinedButton.icon(
                    onPressed: () => _bridge.composeDraft('chat',analysisDraft(output)),
                    icon: const Icon(Icons.chat_outlined),
                    label: const Text('带回对话分析'),
                  ),
              ],
            ),
            if (retry || _cancelable.contains(status))
              OutlinedButton(
                onPressed: _busy || !_canManage || id.isEmpty
                    ? null
                    : () => _manage(item),
                child: Text(retry ? '再次回收' : '取消任务'),
              ),
          ],
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: Align(
        alignment: Alignment.topCenter,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 720),
          child: RefreshIndicator(
            onRefresh: () => _load(profiles: true),
            child: ListView.builder(
              physics: const AlwaysScrollableScrollPhysics(),
              keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 32),
              itemCount: 1 + _items.length,
              itemBuilder: (context, index) => index == 0
                  ? _composer(context)
                  : _history(context, _items[index - 1]),
            ),
          ),
        ),
      ),
    );
  }
}
