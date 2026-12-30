import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../bridge.dart';

part 'chat/data.dart';
part 'chat/history.dart';
part 'chat/messages.dart';

class ChatScreen extends StatelessWidget {
  const ChatScreen({super.key, required this.bridge});

  final AppBridge bridge;

  @override
  Widget build(BuildContext context) {
    final owner = bridge.state['User']?['ID'];
    if (owner is! int) return const SizedBox.shrink();
    return _ChatSession(
      key: ValueKey((bridge, owner)),
      bridge: bridge,
      owner: owner,
    );
  }
}

enum _Panel { chat, history, models }

class _ChatSession extends StatefulWidget {
  const _ChatSession({
    super.key,
    required this.bridge,
    required this.owner,
  });

  final AppBridge bridge;
  final int owner;

  @override
  State<_ChatSession> createState() => _ChatSessionState();
}

class _ChatSessionState extends State<_ChatSession> with WidgetsBindingObserver {
  final _input = TextEditingController();
  _Panel _panel = _Panel.chat;
  String _id = '';
  String _title = '';
  _Model? _model;
  List<_Turn> _turns = [];
  bool _sending = false;
  bool _stopping = false;
  bool _reading = false;
  bool _foreground = true;
  String? _readError;
  String? _sendError;
  Json? _unconfirmed;
  int _failures = 0;
  Timer? _timer;

  // 切换对话使所有回调过期。进后台只暂停读取，不丢弃已在途的发送回执。
  int _selection = 0;
  int _sync = 0;

  AppBridge get _bridge => widget.bridge;
  bool get _live => mounted && _bridge.state['User']?['ID'] == widget.owner;
  bool get _visible => _live && _foreground && _panel == _Panel.chat;
  bool _current(int selection) => _live && _selection == selection;
  bool _syncing(int sync) => _visible && _sync == sync;

  List<_Choice> get _choices => _Choice.fromState(_bridge.state);
  _Choice? get _preferred => _choices.where((c) => c.preferred).firstOrNull;
  _Choice? get _choice => _choices.where((c) => c.model == _model).firstOrNull;
  _Turn? get _active =>
      _turns.isNotEmpty && _turns.last.running ? _turns.last : null;

  @override
  void initState() {
    super.initState();
    _model = _preferred?.model;
    final draft = _bridge.consumeDraft();
    if (draft.isNotEmpty) {
      _model ??= _choices.firstOrNull?.model;
      _input.text = draft;
    }
    final binding = WidgetsBinding.instance;
    binding.addObserver(this);
    _foreground = binding.lifecycleState == null ||
        binding.lifecycleState == AppLifecycleState.resumed;
  }

  void _pauseSync() {
    _sync++;
    _timer?.cancel();
    _timer = null;
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (!_live) return;
    final resumed = state == AppLifecycleState.resumed;
    if (_foreground == resumed) return;
    _foreground = resumed;
    _pauseSync();
    if (resumed) _restore();
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _pauseSync();
    _input.dispose();
    super.dispose();
  }

  void _show(_Panel panel) {
    if (!_live) return;
    FocusScope.of(context).unfocus();
    _pauseSync();
    setState(() => _panel = panel);
    if (panel == _Panel.chat) _restore();
  }

  void _restore() {
    if (_visible && _id.isNotEmpty && !_sending) _read();
  }

  void _select({_Thread? thread, _Model? model, bool stayInHistory = false}) {
    if (!_live) return;
    FocusScope.of(context).unfocus();
    _pauseSync();
    _input.clear();
    final next = thread?.model ?? model ?? _choice?.model ?? _preferred?.model;
    setState(() {
      _selection++;
      _panel = stayInHistory ? _Panel.history : _Panel.chat;
      _id = thread?.id ?? '';
      _title = thread?.title ?? '';
      _model = next;
      _turns = [];
      _sending = _stopping = _reading = false;
      _readError = _sendError = null;
      _unconfirmed = null;
      _failures = 0;
    });
    if (thread != null) _read();
  }

  Future<void> _read() async {
    if (!_visible || _id.isEmpty || _sending) return;
    _pauseSync();
    final sync = _sync;
    setState(() {
      _reading = true;
      _readError = null;
    });
    try {
      final result = await _bridge.api('chat/read', {'ID': _id});
      if (!_syncing(sync)) return;
      final thread = _Thread(result['Thread'] as Json);
      final turns = (result['Turns'] as List)
          .map((data) => _Turn(data as Json))
          .toList();
      // read 也可能拿到滞后的快照，不能让终态回到生成中或抹去已有内容。
      final known = {for (final turn in _turns) turn.id: turn};
      for (var i = 0; i < turns.length; i++) {
        final prior = known.remove(turns[i].id);
        if (prior != null && turns[i].version <= prior.version) turns[i] = prior;
      }
      final running = turns.where((t) => t.running);
      final active = running.firstOrNull;
      if (thread.id != _id ||
          thread.model != _model ||
          known.isNotEmpty ||
          running.length > 1 ||
          thread.active != (active?.id ?? '') ||
          (active != null && active != turns.last)) {
        throw const FormatException('对话快照不一致');
      }
      final previous = _active;
      setState(() {
        _title = thread.title;
        _turns = turns;
        _reading = false;
        if (previous?.id != active?.id) _stopping = false;
        _failures = 0;
      });
      if (active != null) _watch(sync);
    } catch (error) {
      if (!_syncing(sync)) return;
      setState(() {
        _reading = false;
        _readError = _message(error);
      });
      if (_active != null) _retry(sync, _read);
    }
  }

  void _retry(int sync, VoidCallback action) {
    final seconds = 1 << math.min(_failures, 4);
    setState(() => _failures++);
    _timer = Timer(Duration(seconds: seconds), () {
      if (_syncing(sync)) action();
    });
  }

  Future<void> _watch(int sync) async {
    final turn = _active;
    if (!_syncing(sync) || turn == null) return;
    // 服务端最多等 8 秒。断网时即使底层 Future 不结束，也能按已有版本恢复。
    final deadline = Timer(const Duration(seconds: 15), () {
      if (!_syncing(sync)) return;
      _pauseSync();
      final nextSync = _sync;
      _retry(nextSync, () => _watch(nextSync));
    });
    _timer = deadline;
    try {
      final result = await _bridge.api('chat/watch', {
        'ID': _id,
        'TurnID': turn.id,
        'Version': turn.version,
      });
      if (!_syncing(sync)) return;
      final next = _Turn(result['Turn'] as Json);
      if (next.id != turn.id) throw const FormatException('回复编号不一致');
      // watch 给出的是全量快照。相同版本是长轮询超时，旧版本不能回退内容。
      if (next.version > turn.version || _failures > 0) {
        setState(() {
          _failures = 0;
          if (next.version > turn.version) _turns.last = next;
          if (_active == null) _stopping = false;
        });
      }
      if (_active == null) return;
      _timer = Timer(
        Duration(milliseconds: next.version > turn.version ? 80 : 300),
        () => _watch(sync),
      );
    } catch (_) {
      if (_syncing(sync)) _retry(sync, () => _watch(sync));
    } finally {
      deadline.cancel();
    }
  }

  Future<void> _send() async {
    final choice = _choice;
    final text = _input.text;
    if (!_visible || _sending || _reading || _readError != null ||
        _active != null || _turns.length >= 50 || choice == null ||
        text.trim().isEmpty) {
      return;
    }
    if (utf8.encode(text).length > 8192) {
      _bridge.notify('消息超过 8192 字节，请分段发送');
      return;
    }
    final selection = _selection;
    setState(() {
      _sending = true;
      _sendError = null;
    });
    try {
      // 用户明确再次发送同一草稿时复用请求号，避免回执丢失后重复创建轮次。
      final request = _unconfirmed?['Text'] == text ? _unconfirmed! : <String, dynamic>{
        'ID': _id,
        'ProfileID': choice.model.profile,
        'Model': choice.model.name,
        'Text': text,
        'RequestID': _bridge.newRequestId(),
      };
      if (utf8.encode(jsonEncode(request)).length > 32768) {
        _bridge.notify('消息编码后超过请求上限，请分段发送');
        return;
      }
      _unconfirmed = request;
      final result = await _bridge.api('chat/send', request);
      if (!_current(selection)) return;
      final threadId = _requiredId(result['ThreadID']);
      final turnId = _requiredId(result['TurnID']);
      if (_id.isNotEmpty && threadId != _id) {
        throw const FormatException('对话编号不一致');
      }
      _pauseSync();
      _input.clear();
      setState(() {
        _unconfirmed = null;
        _id = threadId;
        if (_title.isEmpty) _title = text.trim().split('\n').first;
        if (!_turns.any((t) => t.id == turnId)) {
          _turns.add(_Turn.pending(turnId, text));
        }
      });
      if (_visible && _active != null) _watch(_sync);
    } catch (error) {
      if (_current(selection)) setState(() => _sendError = _message(error));
    } finally {
      if (_current(selection)) setState(() => _sending = false);
    }
  }

  Future<void> _stop() async {
    final turn = _active;
    if (!_visible || _stopping || turn == null) return;
    final selection = _selection;
    setState(() => _stopping = true);
    try {
      final result = await _bridge.api('chat/stop', {'ID': _id, 'TurnID': turn.id});
      if (result['ok'] != true) throw const FormatException();
      // 保持轮询，只有 watch/read 确认终态后才能再次发送。
    } catch (error) {
      if (!_current(selection) || _active?.id != turn.id) return;
      setState(() => _stopping = false);
      _bridge.notify('无法确认停止结果，${_message(error)}');
    }
  }

  void _settings() {
    if (_live) _bridge.navigate('settings');
  }

  @override
  Widget build(BuildContext context) {
    if (_panel == _Panel.history) {
      return _History(
        bridge: _bridge,
        isLive: () => _live,
        onBack: () => _show(_Panel.chat),
        onOpen: (thread) => _select(thread: thread),
        onDeleted: (id) {
          if (_id == id) _select(stayInHistory: true);
        },
        busyId: _sending ? _id : '',
      );
    }
    final choices = _choices;
    final choice = choices.where((c) => c.model == _model).firstOrNull;
    if (_panel == _Panel.models) {
      return _ModelPicker(
        choices: choices,
        current: _model,
        onBack: () => _show(_Panel.chat),
        onSettings: _settings,
        onPick: (model) {
          if (model == _model) {
            _show(_Panel.chat);
          } else {
            _select(model: model);
          }
        },
      );
    }
    final theme = Theme.of(context);
    final modelName = choice == null
        ? (_model?.name ?? '选择模型')
        : '${choice.label} · ${choice.model.name}';
    return Scaffold(
      resizeToAvoidBottomInset: true,
      appBar: AppBar(
        leading: IconButton(
          tooltip: '历史对话',
          icon: const Icon(Icons.history_rounded),
          onPressed: () => _show(_Panel.history),
        ),
        titleSpacing: 0,
        toolbarHeight: math.max(68.0, MediaQuery.textScalerOf(context).scale(42) + 20),
        title: InkWell(
          borderRadius: BorderRadius.circular(12),
          onTap: () => _show(_Panel.models),
          child: Semantics(
            button: true,
            label: '选择模型',
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(_title.isEmpty ? '新对话' : _title,
                    maxLines: 1, overflow: TextOverflow.ellipsis,
                    style: theme.textTheme.titleMedium),
                Row(children: [
                  Flexible(child: Text(modelName, maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.primary))),
                  const Icon(Icons.expand_more, size: 18),
                ]),
              ],
            ),
          ),
        ),
        actions: [
          IconButton(tooltip: '新对话', onPressed: () => _select(),
            icon: const Icon(Icons.edit_square)),
          IconButton(tooltip: '设置', onPressed: _settings,
            icon: const Icon(Icons.settings_outlined)),
        ],
      ),
      body: SafeArea(
        top: false,
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 780),
            child: LayoutBuilder(builder: (context, constraints) {
              final height = constraints.maxHeight;
              return Column(children: [
                Expanded(child: _content(choice, choices.isNotEmpty)),
                ConstrainedBox(
                  constraints: BoxConstraints(
                    maxHeight: math.min(height, math.max(76.0, height * .7)),
                  ),
                  child: SingleChildScrollView(
                    reverse: true,
                    child: _composer(choice, choices.isNotEmpty),
                  ),
                ),
              ]);
            }),
          ),
        ),
      ),
    );
  }

  Widget _content(_Choice? choice, bool hasModels) {
    if (_turns.isNotEmpty) {
      return _Messages(key: ValueKey(_selection), turns: _turns, stopping: _stopping,
        review: _bridge.state['User']?['Admin'] == true && _bridge is DraftBridge
            ? (script) => _bridge.composeDraft('jobs',script) : null);
    }
    if (_id.isNotEmpty) {
      return Center(child: Text(_reading ? '正在读取对话…' : '暂无消息'));
    }
    return _Welcome(
      hasModels: hasModels,
      hasChoice: choice != null,
      onHistory: () => _show(_Panel.history),
      onModels: () => _show(_Panel.models),
      onSettings: _settings,
    );
  }

  Widget _composer(_Choice? choice, bool hasModels) {
    if (_reading) return const LinearProgressIndicator();
    if (_readError != null && _active == null) {
      return _Notice('读取失败，$_readError', '重试', _read);
    }
    if (_active == null && _turns.length >= 50) {
      return _Notice('已到 50 轮上限', '新对话', () => _select());
    }
    if (_active == null && choice == null) {
      if (_id.isEmpty) return const SizedBox.shrink();
      return _Notice(
        '原连接或模型不可用，此对话只读',
        hasModels ? '换模型新建' : '去设置',
        hasModels ? () => _show(_Panel.models) : _settings,
      );
    }
    return _Composer(
      input: _input,
      sending: _sending,
      stopping: _stopping,
      active: _active != null,
      onSend: _send,
      onStop: _stop,
      notice: _failures > 0
          ? _Notice('连接中断，正在重连', '立即重连', _read)
          : _sendError != null
              ? _Notice('$_sendError。请先核对历史，消息未自动重发。',
                  '查看历史', () => _show(_Panel.history))
              : null,
    );
  }
}
