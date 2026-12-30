part of '../settings_screen.dart';

class _Summary extends StatelessWidget {
  const _Summary({
    required this.icon,
    required this.label,
    required this.title,
    required this.subtitle,
  });

  final IconData icon;
  final String label;
  final String title;
  final String subtitle;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final colors = theme.colorScheme;
    return DecoratedBox(
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(20),
        color: colors.primaryContainer,
      ),
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(children: [
              Icon(icon, size: 20, color: colors.onPrimaryContainer),
              const SizedBox(width: 8),
              Expanded(child: Text(label, style: TextStyle(color: colors.onPrimaryContainer))),
            ]),
            const SizedBox(height: 10),
            Text(title, style: theme.textTheme.titleLarge?.copyWith(
              color: colors.onPrimaryContainer,
              fontWeight: FontWeight.bold,
            )),
            const SizedBox(height: 4),
            Text(subtitle, style: TextStyle(color: colors.onPrimaryContainer)),
          ],
        ),
      ),
    );
  }
}

class _ProfileCard extends StatelessWidget {
  const _ProfileCard({
    required this.profile,
    required this.provider,
    required this.onChoose,
    required this.onEdit,
    required this.onDelete,
  });

  final Json profile;
  final Json provider;
  final VoidCallback onChoose;
  final VoidCallback onEdit;
  final VoidCallback onDelete;

  @override
  Widget build(BuildContext context) {
    final cloud = provider['Kind'] == 'cloud';
    final selected = profile['Default'] == true;
    final models = profile.models;
    final theme = Theme.of(context);
    return Card(
      margin: const EdgeInsets.only(top: 14),
      elevation: 0,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: BorderSide(color: theme.colorScheme.outlineVariant),
      ),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(children: [
              Expanded(child: Text(profile.text('Label'), style: theme.textTheme.titleMedium)),
              if (selected)
                Icon(Icons.check_circle, color: theme.colorScheme.primary, semanticLabel: '当前默认'),
            ]),
            const SizedBox(height: 4),
            Text([
              provider.text('Title'),
              profile.text('Protocol'),
              if (cloud) profile.text('Region') else '${models.length} 个模型',
            ].join(' · ')),
            Text(profile.text('Endpoint'), style: theme.textTheme.bodySmall),
            if (!cloud && profile['CanList'] != true)
              const Text('仅支持手填模型，当前地址暂不可用于在线对话。')
            else if (!cloud && models.isEmpty)
              const Text('在编辑中手填或读取模型列表。'),
            const SizedBox(height: 8),
            Wrap(
              crossAxisAlignment: WrapCrossAlignment.center,
              spacing: 4,
              children: [
                if (cloud ? !selected : models.isNotEmpty)
                  OutlinedButton(
                    onPressed: onChoose,
                    child: Text(cloud ? '设为默认' : '选择模型'),
                  ),
                TextButton(onPressed: onEdit, child: const Text('编辑')),
                IconButton(
                  tooltip: '删除连接',
                  icon: const Icon(Icons.delete_outline),
                  color: theme.colorScheme.error,
                  onPressed: onDelete,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _ModelPicker extends StatelessWidget {
  const _ModelPicker({required this.profile, required this.onSelect});

  final Json profile;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    final models = profile.models;
    return ListView.builder(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 32),
      itemCount: models.length + 1,
      itemBuilder: (context, index) {
        if (index == 0) {
          return Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Text('${profile.text('Label')} · 仅影响新对话，已有对话沿用原模型。'),
          );
        }
        final model = models[index - 1];
        final selected = profile['Default'] == true && profile['Selected'] == model;
        return ListTile(
          contentPadding: EdgeInsets.zero,
          title: Text(model),
          selected: selected,
          trailing: selected ? const Icon(Icons.check_circle) : null,
          onTap: () => onSelect(model),
        );
      },
    );
  }
}
