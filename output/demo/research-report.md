# 科研分析报告

## 研究问题

查内部临港店手册的周末客流图，找出柜台和取餐柜各自的订单高峰时段与订单量。
公开检索：10.1007/s10068-025-01956-2、10.1371/journal.pone.0325449
任务目标：对比两篇研究的数据和方法并给出周末排班建议。

## 关键数据

- 柜台订单 · 17—20 时 · 108笔
- 取餐柜订单 · 20—22 时 · 74笔

## 论文对照

### 《Development of an AI-based restaurant menu demand prediction model utilizing sales and meteorological data》摘要
- 数据：使用历史销售和气象数据进行需求预测
- 数据原句：This study developed an AI-based system that predicts menu-specific daily sales using historical sales and meteorological data collected from 2021 to 2023.
- 方法：采用深度神经网络对菜单项进行多类分类建模
- 方法原句：Approximately 384 menu items were individually modeled using deep neural networks configured for multi-class classification.

### 《A comparative study of various statistical and machine learning models for predicting restaurant demand in Bangladesh》摘要
- 数据：利用餐厅历史销售数据预测特定产品销量
- 数据原句：The historical sales data was obtained from a restaurant in Bangladesh, and five specific products were chosen for the purpose of predicting sales.
- 方法：采用两种统计模型与三种机器学习模型进行对比分析
- 方法原句：In recognition of these difficulties, the study seeks to produce predictions by employing two statistical models and three machine learning models.

## 综合结论

公开研究显示，历史销售与气象数据可用于需求预测，机器学习模型如随机森林和多层感知机在预测中表现优异，可借鉴其方法预测周末订单高峰。

## 行动建议

- 柜台在17—20时加强人员配置
  - [《demo-979132dec2-krusty-krab-harbor-operations-v2.pdf》第 3 页（v2）图表](<http://127.0.0.1:8090/api/documents/14/pdf#page=3>)
- 取餐柜在20—22时增加人力
  - [《demo-979132dec2-krusty-krab-harbor-operations-v2.pdf》第 3 页（v2）图表](<http://127.0.0.1:8090/api/documents/14/pdf#page=3>)
- 参考AI模型方法预测周末订单趋势
  - [《Development of an AI-based restaurant menu demand prediction model utilizing sales and meteorological data》摘要](<https://doi.org/10.1007/s10068-025-01956-2>)
  - [《A comparative study of various statistical and machine learning models for predicting restaurant demand in Bangladesh》摘要](<https://doi.org/10.1371/journal.pone.0325449>)

## 证据局限

现有资料未给出各岗位的处理能力与等待时长

## 内部依据

- [《demo-979132dec2-krusty-krab-harbor-operations-v2.pdf》第 3 页（v2）图表](<http://127.0.0.1:8090/api/documents/14/pdf#page=3>)

## 公开依据

- [《Development of an AI-based restaurant menu demand prediction model utilizing sales and meteorological data》摘要](<https://doi.org/10.1007/s10068-025-01956-2>)
- [《A comparative study of various statistical and machine learning models for predicting restaurant demand in Bangladesh》摘要](<https://doi.org/10.1371/journal.pone.0325449>)
