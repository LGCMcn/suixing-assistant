part of '../chat_screen.dart';

class _Welcome extends StatelessWidget {
  const _Welcome({
    required this.hasModels,
    required this.hasChoice,
    required this.onHistory,
    required this.onModels,
    required this.onSettings,
  });

  final bool hasModels;
  final bool hasChoice;
  final VoidCallback onHistory;
  final VoidCallback onModels;
  final VoidCallback onSettings;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.forum_outlined, color: theme.colorScheme.primary, size: 40),
            const SizedBox(height: 16),
            Text('随行助手', style: theme.textTheme.headlineSmall),
            const SizedBox(height: 8),
            Text(
              hasChoice ? '今天想聊点什么？' : hasModels
                  ? '选择一个模型开始对话。'
                  : '添加可用的模型连接后即可开始对话。',
              textAlign: TextAlign.center,
              style: theme.textTheme.bodyLarge?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
            const SizedBox(height: 20),
            if (!hasChoice)
              FilledButton(
                onPressed: hasModels ? onModels : onSettings,
                child: Text(hasModels ? '选择模型' : '去设置'),
              ),
            TextButton.icon(
              onPressed: onHistory,
              icon: const Icon(Icons.history_rounded, size: 18),
              label: const Text('继续之前的对话'),
            ),
          ],
        ),
      ),
    );
  }
}

class _Messages extends StatelessWidget {
  const _Messages({super.key, required this.turns, required this.stopping, this.review});
  final ValueChanged<String>? review;

  final List<_Turn> turns;
  final bool stopping;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final colors = theme.colorScheme;
    final prose = theme.textTheme.bodyLarge?.copyWith(height: 1.55);
    return ListView.builder(
      reverse: true,
      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
      padding: const EdgeInsets.fromLTRB(18, 16, 18, 8),
      itemCount: turns.length,
      itemBuilder: (context, index) {
        final turn = turns[turns.length - 1 - index];
        final failed = turn.status == 'failed' || turn.status == 'interrupted';
        return Padding(
          key: ValueKey(turn.id),
          padding: const EdgeInsets.only(bottom: 20),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Align(
                alignment: AlignmentDirectional.centerEnd,
                child: Container(
                  margin: const EdgeInsetsDirectional.only(start: 32),
                  padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
                  decoration: BoxDecoration(
                    color: colors.primaryContainer,
                    borderRadius: const BorderRadius.only(
                      topLeft: Radius.circular(20),
                      topRight: Radius.circular(20),
                      bottomLeft: Radius.circular(20),
                      bottomRight: Radius.circular(5),
                    ),
                  ),
                  child: SelectableText(turn.text,
                      style: prose?.copyWith(color: colors.onPrimaryContainer)),
                ),
              ),
              const SizedBox(height: 18),
              Row(children: [
                Icon(Icons.forum_outlined, size: 18, color: colors.primary),
                const SizedBox(width: 6),
                Flexible(child: Text('随行助手', style: theme.textTheme.labelLarge)),
              ]),
              if (turn.answer.isNotEmpty) ...[
                const SizedBox(height: 8),
                SelectableText(turn.answer, style: prose),
                if (review != null && turn.status == 'done')
                  for (final snippet in shellExamples(turn.answer).indexed)
                    OutlinedButton.icon(
                      onPressed: () => review!(snippet.$2),
                      icon: const Icon(Icons.cloud_outlined),
                      label: Text('审核第 ${snippet.$1 + 1} 段云命令'),
                    ),
              ],
              if (turn.status != 'done' || turn.issue.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 8),
                  child: Semantics(
                    liveRegion: true,
                    child: Text(
                      [turn.running && stopping ? '正在停止' : _Turn.labels[turn.status]!, turn.issue]
                          .where((s) => s.isNotEmpty).join(' · '),
                      style: theme.textTheme.bodyMedium?.copyWith(
                        color: failed ? colors.error : colors.onSurfaceVariant,
                      ),
                    ),
                  ),
                ),
            ],
          ),
        );
      },
    );
  }
}

class _Notice extends StatelessWidget {
  const _Notice(this.message, this.action, this.onPressed);

  final String message;
  final String action;
  final VoidCallback onPressed;

  @override
  Widget build(BuildContext context) => Semantics(
    liveRegion: true,
    child: Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
      child: Wrap(
        spacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          Text(message),
          TextButton(onPressed: onPressed, child: Text(action)),
        ],
      ),
    ),
  );
}

class _Composer extends StatelessWidget {
  const _Composer({
    required this.input,
    required this.sending,
    required this.stopping,
    required this.active,
    required this.onSend,
    required this.onStop,
    this.notice,
  });

  final TextEditingController input;
  final bool sending;
  final bool stopping;
  final bool active;
  final VoidCallback onSend;
  final VoidCallback onStop;
  final Widget? notice;

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (notice != null) notice!,
        Container(
          margin: const EdgeInsets.fromLTRB(12, 4, 12, 12),
          padding: const EdgeInsets.fromLTRB(16, 4, 4, 4),
          decoration: BoxDecoration(
            color: colors.surface,
            border: Border.all(color: colors.outlineVariant),
            borderRadius: BorderRadius.circular(26),
          ),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: [
              Expanded(
                child: TextField(
                  controller: input,
                  readOnly: sending,
                  minLines: 1,
                  maxLines: 4,
                  keyboardType: TextInputType.multiline,
                  textInputAction: TextInputAction.newline,
                  decoration: InputDecoration(
                    hintText: active ? '继续输入…' : '输入消息…',
                    hintMaxLines: 1,
                    border: InputBorder.none,
                  ),
                ),
              ),
              const SizedBox(width: 4),
              if (active)
                IconButton.filled(
                  tooltip: stopping ? '正在停止' : '停止回答',
                  onPressed: stopping ? null : onStop,
                  icon: const Icon(Icons.stop_rounded),
                )
              else
                ValueListenableBuilder<TextEditingValue>(
                  valueListenable: input,
                  builder: (context, value, _) => IconButton.filled(
                    tooltip: sending ? '正在发送' : '发送',
                    onPressed: sending || value.text.trim().isEmpty ? null : onSend,
                    icon: Icon(sending ? Icons.schedule : Icons.arrow_upward_rounded),
                  ),
                ),
            ],
          ),
        ),
      ],
    );
  }
}
