part of '../chat_screen.dart';

class _PanelPage extends StatelessWidget {
  const _PanelPage({
    required this.title,
    required this.onBack,
    required this.body,
    this.action,
  });

  final String title;
  final VoidCallback? onBack;
  final Widget body;
  final Widget? action;

  @override
  Widget build(BuildContext context) => PopScope(
    canPop: false,
    onPopInvokedWithResult: (didPop, _) {
      if (!didPop) onBack?.call();
    },
    child: Scaffold(
      appBar: AppBar(
        leading: IconButton(
          tooltip: '返回对话',
          onPressed: onBack,
          icon: const BackButtonIcon(),
        ),
        title: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis),
        actions: [if (action != null) action!],
      ),
      body: SafeArea(
        top: false,
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 780),
            child: body,
          ),
        ),
      ),
    ),
  );
}

class _ModelPicker extends StatelessWidget {
  const _ModelPicker({
    required this.choices,
    required this.current,
    required this.onPick,
    required this.onBack,
    required this.onSettings,
  });

  final List<_Choice> choices;
  final _Model? current;
  final ValueChanged<_Model> onPick;
  final VoidCallback onBack;
  final VoidCallback onSettings;

  @override
  Widget build(BuildContext context) => _PanelPage(
    title: '选择模型',
    onBack: onBack,
    body: ListView.builder(
      padding: const EdgeInsets.fromLTRB(12, 8, 12, 28),
      itemCount: choices.length + 2,
      itemBuilder: (context, index) {
        if (index == 0) {
          return Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 20),
            child: Text(choices.isEmpty
                ? '还没有可用模型，请先添加模型连接。'
                : '切换模型将新建对话，原对话和草稿不会随之发送。'),
          );
        }
        if (index == choices.length + 1) {
          return ListTile(
            leading: const Icon(Icons.tune_rounded),
            title: const Text('管理模型连接'),
            onTap: onSettings,
          );
        }
        final choice = choices[index - 1];
        final selected = current == choice.model;
        return ListTile(
          selected: selected,
          shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
          selectedTileColor: Theme.of(context).colorScheme.primaryContainer,
          title: Text(choice.model.name),
          subtitle: Text(choice.label),
          trailing: selected ? const Icon(Icons.check_rounded) : null,
          onTap: () => onPick(choice.model),
        );
      },
    ),
  );
}

class _History extends StatefulWidget {
  const _History({
    required this.bridge,
    required this.isLive,
    required this.busyId,
    required this.onBack,
    required this.onOpen,
    required this.onDeleted,
  });

  final AppBridge bridge;
  final bool Function() isLive;
  final String busyId;
  final VoidCallback onBack;
  final ValueChanged<_Thread> onOpen;
  final ValueChanged<String> onDeleted;

  @override
  State<_History> createState() => _HistoryState();
}

class _HistoryState extends State<_History> with WidgetsBindingObserver {
  final _threads = <String, _Thread>{};
  String _next = '';
  String? _error;
  String? _confirm;
  bool _loading = false;
  bool _deleting = false;
  int _page = 0;

  bool get _live => mounted && widget.isLive();

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _load();
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && _live && !_deleting) {
      _load();
    }
  }

  Future<void> _load({bool more = false}) async {
    if (!_live || _deleting || (more && (_loading || _next.isEmpty))) return;
    final page = ++_page;
    final cursor = more ? _next : '';
    setState(() {
      _loading = true;
      _error = _confirm = null;
      if (!more) {
        _threads.clear();
        _next = '';
      }
    });
    try {
      final data = await widget.bridge.api('chat/list', {'Cursor': cursor});
      if (!_live || _page != page) return;
      final items = [
        for (final item in data['Threads'] as List)
          _Thread(item as Json),
      ];
      final next = data['NextCursor'] as String;
      setState(() {
        for (final item in items) {
          _threads[item.id] = item;
        }
        _next = next == cursor ? '' : next;
      });
    } catch (error) {
      if (_live && _page == page) setState(() => _error = _message(error));
    } finally {
      if (_live && _page == page) setState(() => _loading = false);
    }
  }

  Future<void> _delete(_Thread thread) async {
    if (!_live || _deleting || _loading || thread.active.isNotEmpty ||
        widget.busyId == thread.id || _confirm != thread.id) {
      return;
    }
    setState(() => _deleting = true);
    try {
      final data = await widget.bridge.api('chat/delete', {'ID': thread.id});
      if (!_live) return;
      if (data['ok'] != true) throw const FormatException();
      setState(() => _threads.remove(thread.id));
      widget.onDeleted(thread.id);
    } catch (error) {
      if (_live) widget.bridge.notify('删除失败，${_message(error)}');
    } finally {
      if (_live) {
        setState(() {
          _deleting = false;
          _confirm = null;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final rows = _threads.values.toList();
    return _PanelPage(
      title: '历史对话',
      onBack: _deleting ? null : widget.onBack,
      action: IconButton(
        tooltip: '刷新历史',
        icon: const Icon(Icons.refresh_rounded),
        onPressed: _loading || _deleting ? null : _load,
      ),
      body: RefreshIndicator(
        onRefresh: () async {
          if (!_loading) await _load();
        },
        child: ListView.builder(
          physics: const AlwaysScrollableScrollPhysics(),
          padding: const EdgeInsets.fromLTRB(8, 4, 8, 24),
          itemCount: rows.length + 1,
          itemBuilder: (context, index) {
            if (index == rows.length) return _footer();
            final thread = rows[index];
            final running = thread.active.isNotEmpty;
            final confirming = _confirm == thread.id;
            return Column(
              key: ValueKey(thread.id),
              children: [
                ListTile(
                  title: Text(thread.title.isEmpty ? '未命名对话' : thread.title,
                      maxLines: 2, overflow: TextOverflow.ellipsis),
                  subtitle: Text(
                    thread.subtitle,
                    maxLines: 1, overflow: TextOverflow.ellipsis,
                  ),
                  trailing: running
                      ? const Tooltip(message: '打开对话后可停止回答',
                          child: Icon(Icons.hourglass_top_rounded))
                      : IconButton(
                          tooltip: '删除对话',
                          icon: const Icon(Icons.delete_outline_rounded),
                          onPressed: _loading || _deleting || widget.busyId == thread.id
                              ? null
                              : () => setState(() => _confirm = thread.id),
                        ),
                  onTap: _deleting ? null : () => widget.onOpen(thread),
                ),
                if (confirming)
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 12),
                    child: Wrap(
                      crossAxisAlignment: WrapCrossAlignment.center,
                      spacing: 8,
                      children: [
                        const Text('删除后无法恢复'),
                        TextButton(
                          onPressed: _deleting ? null : () => setState(() => _confirm = null),
                          child: const Text('取消'),
                        ),
                        TextButton(
                          onPressed: _deleting ? null : () => _delete(thread),
                          child: Text(_deleting ? '正在删除' : '确认删除',
                            style: TextStyle(color: Theme.of(context).colorScheme.error)),
                        ),
                      ],
                    ),
                  ),
              ],
            );
          },
        ),
      ),
    );
  }

  Widget _footer() {
    if (_loading) return const LinearProgressIndicator();
    if (_error != null) {
      return _Notice('加载失败，$_error', '重试', () => _load(more: _next.isNotEmpty));
    }
    if (_next.isNotEmpty) {
      return TextButton(
        onPressed: _deleting ? null : () => _load(more: true),
        child: const Text('加载更多'),
      );
    }
    if (_threads.isEmpty) {
      return const Padding(
        padding: EdgeInsets.all(32),
        child: Center(child: Text('还没有历史对话')),
      );
    }
    return const SizedBox.shrink();
  }
}
